<?php

namespace App\Http\Controllers;

use App\Events\WatchPartyMessageSent;
use App\Events\WatchPartyUpdated;
use App\Models\User;
use App\Services\Cache\InMemoryCatalogService;
use App\Services\RealtimeEventStore;
use Carbon\Carbon;
use Illuminate\Http\JsonResponse;
use Illuminate\Http\Request;
use Illuminate\Support\Facades\Auth;
use Illuminate\Support\Facades\Cache;
use Illuminate\Support\Facades\DB;
use Illuminate\Support\Facades\Hash;
use Illuminate\Support\Str;

class WatchPartyController extends Controller
{
    private function requirePlusUser(): array
    {
        $user = Auth::user();
        if (! $user instanceof User) {
            return [null, response()->json(['error' => 'unauthenticated'], 401)];
        }

        if (! $user->hasActiveAniriumPlus()) {
            return [null, response()->json([
                'error' => 'plus_required',
                'message' => 'As Salas e Watch Parties são exclusivas para assinantes Anirium+.',
            ], 403)];
        }

        if (empty($user->handle)) {
            $prefix = strtolower(trim(explode('@', (string) $user->email)[0] ?? ''));
            $base = preg_replace('/[^a-z0-9._-]/', '', $prefix) ?: ('user'.$user->id);
            $candidate = substr($base, 0, 32);
            $suffix = 2;
            while (DB::table('users')->where('handle', $candidate)->where('id', '!=', $user->id)->exists()) {
                $candidate = substr($base, 0, 28).$suffix;
                $suffix++;
            }
            $user->handle = $candidate;
            $user->saveQuietly();
        }

        return [$user, null];
    }

    public function history(): JsonResponse
    {
        [$user, $error] = $this->requirePlusUser();
        if ($error !== null) {
            return $error;
        }

        $now = now();
        $prefs = DB::table('user_entity_preferences')
            ->where('user_id', $user->id)
            ->where('target_type', 'episode')
            ->orderByDesc('updated_at')
            ->limit(200)
            ->get();

        $episodeIds = $prefs->map(fn ($p) => (string) ($p->entity_id ?: $p->target_id))->filter()->unique()->values()->all();
        $episodesById = [];
        if (! empty($episodeIds)) {
            foreach (DB::table('catalog_episodes')->whereIn('id', $episodeIds)->get(['id', 'work_id', 'number', 'air_date_utc']) as $ep) {
                $episodesById[(string) $ep->id] = $ep;
            }
        }

        // Agrupar por obra: apenas o último episódio visto de cada obra
        $latestByWork = [];
        foreach ($prefs as $pref) {
            $epId = (string) ($pref->entity_id ?: $pref->target_id);
            $ep = $episodesById[$epId] ?? null;
            if (! $ep) {
                continue;
            }
            $workId = (string) $ep->work_id;
            if (isset($latestByWork[$workId])) {
                continue;
            }

            $meta = is_string($pref->metadata ?? null) ? (json_decode($pref->metadata, true) ?: []) : [];
            $pos = (int) ($pref->progress_seconds ?? $meta['position_seconds'] ?? $meta['progress_seconds'] ?? 0);
            $dur = (int) ($pref->duration_seconds ?? $meta['duration_seconds'] ?? 0);
            $status = strtolower((string) ($pref->watch_status ?? $pref->status ?? ''));

            // Regra de watched: status === 'watched' OU tempo >= duração - 5 minutos (300s)
            $isWatched = $status === 'watched'
                || ($dur > 0 && $pos >= max(0, $dur - 300));

            $continueTarget = null;
            if (! $isWatched) {
                $continueTarget = [
                    'type' => 'resume',
                    'episodeId' => $epId,
                    'episodeNumber' => (int) $ep->number,
                    'resumeSeconds' => $pos,
                    'label' => 'Continuar Ep '.((int) $ep->number),
                ];
            } else {
                $nextEp = DB::table('catalog_episodes')
                    ->where('work_id', $workId)
                    ->where('number', '>', (int) $ep->number)
                    ->where(function ($q) use ($now) {
                        $q->whereNull('air_date_utc')
                            ->orWhere('air_date_utc', '<=', $now->toIso8601String());
                    })
                    ->orderBy('number')
                    ->first(['id', 'number']);

                if ($nextEp) {
                    $continueTarget = [
                        'type' => 'next',
                        'episodeId' => (string) $nextEp->id,
                        'episodeNumber' => (int) $nextEp->number,
                        'resumeSeconds' => 0,
                        'label' => 'Continuar: Ep '.((int) $nextEp->number),
                    ];
                }
            }

            $latestByWork[$workId] = [
                'workId' => $workId,
                'workTitle' => null,
                'image' => null,
                'episodeId' => $epId,
                'episodeNumber' => (int) $ep->number,
                'positionSeconds' => $pos,
                'durationSeconds' => $dur,
                'isWatched' => $isWatched,
                'continueTarget' => $continueTarget,
                'updatedAt' => $pref->updated_at,
            ];

            if (count($latestByWork) >= 24) {
                break;
            }
        }

        $workIds = array_keys($latestByWork);
        if (! empty($workIds)) {
            foreach (DB::table('catalog_entity_titles')->whereIn('entity_id', $workIds)->get(['entity_id', 'locale', 'title']) as $t) {
                $wid = (string) $t->entity_id;
                if (isset($latestByWork[$wid]) && ($latestByWork[$wid]['workTitle'] === null || $t->locale === 'en')) {
                    $latestByWork[$wid]['workTitle'] = $t->title;
                }
            }
            foreach (DB::table('catalog_work_assets')->whereIn('work_id', $workIds)->whereNotNull('image_url')->get(['work_id', 'image_url']) as $asset) {
                $wid = (string) $asset->work_id;
                if (isset($latestByWork[$wid]) && $latestByWork[$wid]['image'] === null) {
                    $latestByWork[$wid]['image'] = $asset->image_url;
                }
            }
        }

        return response()->json([
            'items' => array_values($latestByWork),
        ], 200, ['Cache-Control' => 'no-store']);
    }

    public function liveSchedule(): JsonResponse
    {
        [$user, $error] = $this->requirePlusUser();
        if ($error !== null) {
            return $error;
        }

        $now = now();
        $windowStart = $now->copy()->subMinutes(30);
        $windowEnd = $now->copy()->addHours(5);

        // Encerra automaticamente salas públicas live_launch cujo episódio já terminou (> 35 min após launch_at)
        DB::table('watch_party_rooms')
            ->where('mode', 'live_launch')
            ->where('status', '!=', 'ended')
            ->whereNotNull('launch_at')
            ->where('launch_at', '<', $now->copy()->subMinutes(35))
            ->update([
                'status' => 'ended',
                'phase' => 'ended',
                'updated_at' => $now,
            ]);

        $activeLiveRooms = DB::table('watch_party_rooms')
            ->where('mode', 'live_launch')
            ->where('status', '!=', 'ended')
            ->orderByDesc('launch_at')
            ->limit(24)
            ->get();

        $workIds = $activeLiveRooms->pluck('work_id')->filter()->unique()->values()->all();
        $titlesByWorkId = [];
        if (! empty($workIds)) {
            foreach (DB::table('catalog_entity_titles')->whereIn('entity_id', $workIds)->get(['entity_id', 'locale', 'title']) as $row) {
                $eid = (string) $row->entity_id;
                if (! isset($titlesByWorkId[$eid]) || $row->locale === 'en') {
                    $titlesByWorkId[$eid] = $row->title;
                }
            }
        }

        $roomsByWorkEp = [];
        $rooms = collect();
        foreach ($activeLiveRooms as $room) {
            $live = $this->computeLiveState($room, $now);
            $membersCount = DB::table('watch_party_members')
                ->where('room_id', $room->id)
                ->where('last_seen_at', '>=', $now->copy()->subSeconds(45))
                ->count();

            if ($live['liveLocked']) {
                // Fecha automaticamente salas públicas que iniciaram com 0 pessoas
                if ($membersCount === 0) {
                    DB::table('watch_party_rooms')->where('id', $room->id)->update([
                        'status' => 'ended',
                        'phase' => 'ended',
                        'updated_at' => $now,
                    ]);
                }

                continue;
            }
            $launchAt = $room->launch_at ? Carbon::parse($room->launch_at) : null;
            $liveStartsAt = $launchAt?->copy()->addMinutes(5);
            $canEnterRoom = $launchAt === null || $now->greaterThanOrEqualTo($launchAt);
            $secondsUntilOpen = $launchAt && $now->lessThan($launchAt)
                ? (int) $now->diffInSeconds($launchAt)
                : 0;

            $key = strtolower((string) $room->work_id).':'.((int) ($room->episode_number ?? 0));
            $roomsByWorkEp[$key] = true;

            $rooms->push([
                'code' => $room->code,
                'workId' => $room->work_id,
                'workTitle' => $titlesByWorkId[$room->work_id] ?? 'Lançamento Anirium',
                'image' => null,
                'episodeId' => $room->episode_id,
                'episodeNumber' => $room->episode_number !== null ? (int) $room->episode_number : null,
                'launchAt' => $launchAt?->toIso8601String(),
                'liveStartsAt' => $liveStartsAt?->toIso8601String(),
                'canEnterRoom' => $canEnterRoom,
                'secondsUntilOpen' => $secondsUntilOpen,
                'liveLocked' => $live['liveLocked'],
                'liveEdgeSeconds' => $live['liveEdgeSeconds'],
                'membersCount' => $membersCount,
                'controlledBy' => 'Anirium Live',
            ]);
        }

        // Lançamentos automáticos do calendário oficial (janela: últimos 30 min até próximas 5h)
        $dayKeys = ['sundays', 'mondays', 'tuesdays', 'wednesdays', 'thursdays', 'fridays', 'saturdays'];
        $calendar = app(InMemoryCatalogService::class)->getCalendarByDay((bool) $user->canAccessAdultContent());

        foreach ([0, 1] as $dayOffset) {
            $dayDate = $now->copy()->addDays($dayOffset);
            $dayKey = $dayKeys[(int) $dayDate->dayOfWeek] ?? null;
            if (! $dayKey || empty($calendar[$dayKey]) || ! is_array($calendar[$dayKey])) {
                continue;
            }
            foreach ($calendar[$dayKey] as $entry) {
                if (! is_array($entry) || empty($entry['id']) || empty($entry['time'])) {
                    continue;
                }
                if (! preg_match('/^(\d{1,2}):(\d{2})$/', (string) $entry['time'], $m)) {
                    continue;
                }
                $launchAt = $dayDate->copy()->setTime((int) $m[1], (int) $m[2], 0);
                if ($launchAt->lessThan($windowStart) || $launchAt->greaterThan($windowEnd)) {
                    continue;
                }
                $epNum = (int) ($entry['episode'] ?? 1);
                $key = strtolower((string) $entry['id']).':'.$epNum;
                if (isset($roomsByWorkEp[$key])) {
                    continue;
                }
                $roomsByWorkEp[$key] = true;

                $liveStartsAt = $launchAt->copy()->addMinutes(5);
                $canEnterRoom = $now->greaterThanOrEqualTo($launchAt);
                $liveLocked = $now->greaterThanOrEqualTo($liveStartsAt);
                if ($liveLocked) {
                    continue;
                }
                $secondsUntilOpen = $canEnterRoom ? 0 : (int) $now->diffInSeconds($launchAt);
                $liveEdgeSeconds = $liveLocked ? (float) $liveStartsAt->diffInSeconds($now, false) : 0.0;

                $rooms->push([
                    'code' => null,
                    'workId' => strtolower((string) $entry['id']),
                    'workTitle' => (string) ($entry['title'] ?? 'Lançamento Anirium'),
                    'image' => $entry['image'] ?? null,
                    'episodeId' => null,
                    'episodeNumber' => $epNum,
                    'launchAt' => $launchAt->toIso8601String(),
                    'liveStartsAt' => $liveStartsAt->toIso8601String(),
                    'canEnterRoom' => $canEnterRoom,
                    'secondsUntilOpen' => $secondsUntilOpen,
                    'liveLocked' => $liveLocked,
                    'liveEdgeSeconds' => round(max(0.0, $liveEdgeSeconds), 2),
                    'membersCount' => 0,
                    'controlledBy' => 'Anirium Live',
                ]);
            }
        }

        $sorted = $rooms->sortBy('secondsUntilOpen')->values();

        return response()->json([
            'handle' => $user->handle,
            'lives' => $sorted,
        ], 200, ['Cache-Control' => 'no-store']);
    }

    public function findByHandle(string $handle): JsonResponse
    {
        [, $error] = $this->requirePlusUser();
        if ($error !== null) {
            return $error;
        }

        $normalized = ltrim(strtolower(trim($handle)), '@');
        if ($normalized === '') {
            return response()->json(['active' => false], 200);
        }

        $owner = DB::table('users')->whereRaw('LOWER(handle) = ?', [$normalized])->first(['id', 'name', 'handle']);
        if (! $owner) {
            return response()->json(['active' => false, 'reason' => 'user_not_found'], 404);
        }

        $room = DB::table('watch_party_rooms')
            ->where('leader_user_id', $owner->id)
            ->where('mode', 'party')
            ->where('status', '!=', 'ended')
            ->orderByDesc('id')
            ->first();

        if (! $room) {
            return response()->json([
                'active' => false,
                'handle' => $owner->handle,
                'ownerName' => $owner->name,
            ], 200);
        }

        $membersCount = DB::table('watch_party_members')
            ->where('room_id', $room->id)
            ->where('last_seen_at', '>=', now()->subSeconds(45))
            ->count();

        if ($membersCount === 0) {
            DB::table('watch_party_rooms')->where('id', $room->id)->update([
                'status' => 'ended',
                'phase' => 'ended',
                'sync_lock_until' => null,
                'updated_at' => now(),
            ]);

            return response()->json([
                'active' => false,
                'handle' => $owner->handle,
                'ownerName' => $owner->name,
            ], 200, ['Cache-Control' => 'no-store']);
        }

        return response()->json([
            'active' => true,
            'code' => $room->code,
            'handle' => $owner->handle,
            'ownerName' => $owner->name,
            'hasPassword' => ! empty($room->password_hash),
            'workId' => $room->work_id,
            'episodeId' => $room->episode_id,
            'episodeNumber' => $room->episode_number !== null ? (int) $room->episode_number : null,
            'status' => $room->status,
            'membersCount' => $membersCount,
        ], 200, ['Cache-Control' => 'no-store']);
    }

    public function create(Request $request): JsonResponse
    {
        [$user, $error] = $this->requirePlusUser();
        if ($error !== null) {
            return $error;
        }

        $rawEpisodeId = $request->input('episodeId', $request->input('episode_id'));
        $rawWorkId = $request->input('workId', $request->input('work_id'));
        $rawEpisodeNumber = $request->input('episodeNumber', $request->input('episode_number'));

        if (empty($rawWorkId) && is_string($rawEpisodeId) && $rawEpisodeId !== '') {
            if (preg_match('/^([0-9a-f\-]{36}):ep:(\d+)$/i', $rawEpisodeId, $m)) {
                $rawWorkId = $m[1];
                $rawEpisodeNumber = $rawEpisodeNumber ?? (int) $m[2];
                $rawEpisodeId = null;
            } else {
                $epRow = DB::table('catalog_episodes')->where('id', $rawEpisodeId)->first();
                if ($epRow) {
                    $rawWorkId = $epRow->work_id;
                    $rawEpisodeNumber = $rawEpisodeNumber ?? (int) ($epRow->number ?? 1);
                }
            }
        }

        $request->merge(array_filter([
            'workId' => $rawWorkId,
            'episodeId' => $rawEpisodeId,
            'episodeNumber' => $rawEpisodeNumber,
        ], fn ($v) => $v !== null && $v !== ''));

        $validated = $request->validate([
            'mode' => ['nullable', 'string', 'in:party,live_launch'],
            'workId' => ['nullable', 'uuid'],
            'episodeId' => ['nullable', 'uuid'],
            'episodeNumber' => ['nullable', 'integer', 'min:0', 'max:100000'],
            'launchAt' => ['nullable', 'date'],
            'isPublic' => ['nullable', 'boolean'],
            'password' => ['nullable', 'string', 'min:2', 'max:64'],
        ]);

        $mode = $validated['mode'] ?? 'party';
        if ($mode === 'live_launch' && empty($validated['workId'])) {
            return response()->json(['message' => 'The work id field is required for live_launch.'], 422);
        }
        $workId = isset($validated['workId']) ? strtolower($validated['workId']) : null;
        $episodeId = isset($validated['episodeId']) ? strtolower($validated['episodeId']) : null;
        $now = now();

        if ($mode === 'live_launch' && $episodeId !== null) {
            $existing = DB::table('watch_party_rooms')
                ->where('mode', 'live_launch')
                ->where('episode_id', $episodeId)
                ->where('status', '!=', 'ended')
                ->first();

            if ($existing) {
                $this->upsertMember((int) $existing->id, (int) $user->id, 'member', true);

                return response()->json([
                    'code' => $existing->code,
                    'room' => $this->formatRoomState($existing, (int) $user->id, 0),
                ], 200);
            }
        }

        // Encerrar sala party anterior do mesmo líder para manter 1 sala ativa por @handle
        if ($mode === 'party') {
            DB::table('watch_party_rooms')
                ->where('leader_user_id', $user->id)
                ->where('mode', 'party')
                ->where('status', '!=', 'ended')
                ->update(['status' => 'ended', 'updated_at' => $now]);
        }

        $code = strtoupper(Str::random(8));
        $launchAt = isset($validated['launchAt']) ? Carbon::parse($validated['launchAt']) : ($mode === 'live_launch' ? $now : null);
        $passwordHash = ! empty($validated['password']) ? Hash::make($validated['password']) : null;

        $roomId = DB::table('watch_party_rooms')->insertGetId([
            'code' => $code,
            'leader_user_id' => $mode === 'live_launch' ? null : $user->id,
            'mode' => $mode,
            'work_id' => $workId,
            'episode_id' => $episodeId,
            'episode_number' => $validated['episodeNumber'] ?? null,
            'status' => 'lobby_loading',
            'playback_position_seconds' => 0,
            'playback_updated_at' => $now,
            'launch_at' => $launchAt,
            'live_edge_seconds' => 0,
            'is_public' => (bool) ($validated['isPublic'] ?? ($mode === 'live_launch')),
            'password_hash' => $passwordHash,
            'created_at' => $now,
            'updated_at' => $now,
        ]);

        $this->upsertMember((int) $roomId, (int) $user->id, $mode === 'live_launch' ? 'member' : 'leader', true);

        $room = DB::table('watch_party_rooms')->where('id', $roomId)->first();

        return response()->json([
            'code' => $code,
            'room' => $this->formatRoomState($room, (int) $user->id, 0),
        ], 201);
    }

    public function join(Request $request, string $code): JsonResponse
    {
        [$user, $error] = $this->requirePlusUser();
        if ($error !== null) {
            return $error;
        }

        $room = DB::table('watch_party_rooms')->where('code', strtoupper($code))->first();
        if (! $room || $room->status === 'ended') {
            return response()->json(['error' => 'room_not_found'], 404);
        }

        // Salas públicas (live_launch): só permite entrar durante o loading/pré-estreia (antes de iniciar)
        if ($room->mode === 'live_launch') {
            $liveState = $this->computeLiveState($room, now());
            if ($liveState['liveLocked']) {
                return response()->json([
                    'error' => 'live_already_started',
                    'message' => 'Esta Live Pública já iniciou. Só é possível entrar durante o carregamento inicial.',
                ], 403);
            }
        }

        $isLeader = $room->leader_user_id !== null && (int) $room->leader_user_id === (int) $user->id;
        $leaderRule = $room->leader_user_id !== null
            ? DB::table('watch_party_leader_rules')
                ->where('leader_user_id', $room->leader_user_id)
                ->where('target_user_id', $user->id)
                ->first()
            : null;
        $existingMember = DB::table('watch_party_members')
            ->where('room_id', $room->id)
            ->where('user_id', $user->id)
            ->first();
        if (! $isLeader && (($existingMember && ! empty($existingMember->banned_at)) || ($leaderRule && ! empty($leaderRule->banned_at)))) {
            return response()->json([
                'error' => 'banned_from_room',
                'message' => 'Você foi banido das salas deste líder.',
            ], 403);
        }
        if (! $isLeader && ! empty($room->password_hash)) {
            $provided = (string) $request->input('password', '');
            if ($provided === '') {
                return response()->json(['error' => 'password_required', 'message' => 'Esta sala exige senha.'], 403);
            }
            if (! Hash::check($provided, (string) $room->password_hash)) {
                return response()->json(['error' => 'invalid_password', 'message' => 'Senha incorreta.'], 403);
            }
        }

        $isReady = $request->boolean('ready', true);
        $isPersistedMod = ($existingMember && $existingMember->role === 'moderator') || ($leaderRule && (bool) $leaderRule->is_moderator);
        $role = $isLeader ? 'leader' : ($isPersistedMod ? 'moderator' : 'member');
        $this->upsertMember((int) $room->id, (int) $user->id, $role, $isReady);
        if (! $isLeader && $leaderRule && ! empty($leaderRule->muted_until) && Carbon::parse($leaderRule->muted_until)->isFuture()) {
            DB::table('watch_party_members')
                ->where('room_id', $room->id)
                ->where('user_id', $user->id)
                ->update(['muted_until' => $leaderRule->muted_until, 'updated_at' => now()]);
        }

        // Em sala privada: ao entrar um novo participante com episódio ativo, breve sync de 8s
        if (! $isLeader && $room->mode !== 'live_launch' && ! empty($room->episode_id)) {
            $now = now();
            $live = $this->computeLiveState($room, $now);
            DB::table('watch_party_rooms')->where('id', $room->id)->update([
                'status' => 'paused',
                'phase' => 'stabilizing',
                'sync_lock_until' => $now->copy()->addSeconds(8),
                'playback_position_seconds' => $live['effectivePositionSeconds'],
                'playback_updated_at' => $now,
                'updated_at' => $now,
            ]);
            $room = DB::table('watch_party_rooms')->where('id', $room->id)->first();
            $formattedForBroadcast = $this->sanitizeForBroadcast($this->formatRoomState($room, (int) $user->id, 0));
            try {
                broadcast(new WatchPartyUpdated($room->code, $formattedForBroadcast))->toOthers();
            } catch (\Throwable) {
            }
            app(RealtimeEventStore::class)->publish('room:'.strtoupper($room->code), 'watch_party.updated', [
                'room' => $formattedForBroadcast,
            ]);
        } else {
            app(RealtimeEventStore::class)->publish('room:'.strtoupper($room->code), 'watch_party.updated', [
                'room' => $this->sanitizeForBroadcast($this->formatRoomState($room, (int) $user->id, 0)),
            ]);
        }

        return response()->json([
            'status' => 'joined',
            'room' => $this->formatRoomState($room, (int) $user->id, 0),
        ]);
    }

    public function state(Request $request, string $code): JsonResponse
    {
        [$user, $error] = $this->requirePlusUser();
        if ($error !== null) {
            return $error;
        }

        $room = DB::table('watch_party_rooms')->where('code', strtoupper($code))->first();
        if (! $room || $room->status === 'ended') {
            return response()->json(['error' => 'room_not_found'], 404);
        }

        $isLeader = $room->leader_user_id !== null && (int) $room->leader_user_id === (int) $user->id;
        $leaderRule = $room->leader_user_id !== null
            ? DB::table('watch_party_leader_rules')
                ->where('leader_user_id', $room->leader_user_id)
                ->where('target_user_id', $user->id)
                ->first()
            : null;
        $existingMember = DB::table('watch_party_members')
            ->where('room_id', $room->id)
            ->where('user_id', $user->id)
            ->first();

        if (! $isLeader && (($existingMember && ! empty($existingMember->banned_at)) || ($leaderRule && ! empty($leaderRule->banned_at)))) {
            return response()->json([
                'error' => 'banned_from_room',
                'message' => 'Você foi banido das salas deste líder.',
            ], 403);
        }

        if (! $isLeader && ! $existingMember) {
            if (! empty($room->password_hash)) {
                return response()->json([
                    'error' => 'password_required',
                    'message' => 'Esta sala exige senha.',
                ], 403);
            }
            if ($room->mode === 'live_launch' && $this->computeLiveState($room, now())['liveLocked']) {
                return response()->json([
                    'error' => 'live_already_started',
                    'message' => 'Esta Live Pública já iniciou. Só é possível entrar durante o carregamento inicial.',
                ], 403);
            }
        }

        $isPersistedMod = ($existingMember && $existingMember->role === 'moderator') || ($leaderRule && (bool) $leaderRule->is_moderator);
        $role = $isLeader ? 'leader' : ($isPersistedMod ? 'moderator' : 'member');
        $defaultReady = $existingMember ? (bool) $existingMember->is_ready : false;
        $this->upsertMember((int) $room->id, (int) $user->id, $role, $request->boolean('ready', $defaultReady));

        $afterId = max(0, (int) $request->integer('after_id', 0));

        return response()->json([
            'room' => $this->formatRoomState($room, (int) $user->id, $afterId),
        ], 200, ['Cache-Control' => 'no-store']);
    }

    public function control(Request $request, string $code): JsonResponse
    {
        [$user, $error] = $this->requirePlusUser();
        if ($error !== null) {
            return $error;
        }

        $room = DB::table('watch_party_rooms')->where('code', strtoupper($code))->first();
        if (! $room || $room->status === 'ended') {
            return response()->json(['error' => 'room_not_found'], 404);
        }

        // Salas públicas (live_launch): só permite entrar durante o loading/pré-estreia (antes de iniciar)
        if ($room->mode === 'live_launch') {
            $liveState = $this->computeLiveState($room, now());
            if ($liveState['liveLocked']) {
                return response()->json([
                    'error' => 'live_already_started',
                    'message' => 'Esta Live Pública já iniciou. Só é possível entrar durante o carregamento inicial.',
                ], 403);
            }
        }

        if ($room->mode === 'live_launch' || $room->leader_user_id === null || (int) $room->leader_user_id !== (int) $user->id) {
            return response()->json([
                'error' => 'leader_only',
                'message' => 'Apenas o líder da sala pode controlar a reprodução.',
            ], 403);
        }

        $validated = $request->validate([
            'action' => ['required', 'string', 'in:play,pause,seek,change_episode,episode_ended,end'],
            'positionSeconds' => ['nullable', 'numeric', 'min:0', 'max:86400'],
            'workId' => ['nullable', 'uuid'],
            'episodeId' => ['nullable', 'string', 'max:80'],
            'episodeNumber' => ['nullable', 'integer', 'min:0', 'max:100000'],
        ]);

        $now = now();
        $action = $validated['action'];
        $live = $this->computeLiveState($room, $now);
        $currentPos = $live['effectivePositionSeconds'];
        $updates = ['updated_at' => $now, 'playback_updated_at' => $now];
        $inSyncHold = $room->mode === 'live_launch'
            && in_array((string) ($room->phase ?? ''), ['stabilizing', 'overtime'], true)
            && ! empty($room->sync_lock_until)
            && $now->lessThan(Carbon::parse($room->sync_lock_until));

        switch ($action) {
            case 'play':
                if ($inSyncHold) {
                    return response()->json(['room' => $this->formatRoomState($room, (int) $user->id, 0)]);
                }
                $pos = isset($validated['positionSeconds']) ? (float) $validated['positionSeconds'] : $currentPos;
                $updates['status'] = 'playing';
                $updates['phase'] = 'playing';
                $updates['sync_lock_until'] = null;
                $updates['sync_overtime_until'] = null;
                $updates['playback_position_seconds'] = $pos;
                $updates['live_edge_seconds'] = max((float) $room->live_edge_seconds, $pos);
                break;

            case 'pause':
                if ($inSyncHold) {
                    return response()->json(['room' => $this->formatRoomState($room, (int) $user->id, 0)]);
                }
                $pos = isset($validated['positionSeconds']) ? (float) $validated['positionSeconds'] : $currentPos;
                $updates['status'] = 'paused';
                $updates['phase'] = 'playing';
                $updates['sync_lock_until'] = null;
                $updates['sync_overtime_until'] = null;
                $updates['playback_position_seconds'] = $pos;
                break;

            case 'seek':
                $targetPos = (float) ($validated['positionSeconds'] ?? $currentPos);
                $updates['playback_position_seconds'] = $targetPos;
                $updates['live_edge_seconds'] = max((float) $room->live_edge_seconds, $targetPos);
                $jumpDistance = abs($targetPos - $currentPos);
                $activeMembers = DB::table('watch_party_members')
                    ->where('room_id', $room->id)
                    ->whereNull('banned_at')
                    ->where('last_seen_at', '>=', $now->copy()->subSeconds(45))
                    ->count();
                if ($jumpDistance >= 15.0 && $activeMembers >= 2 && $room->mode !== 'live_launch') {
                    $updates['phase'] = 'stabilizing';
                    $updates['sync_lock_until'] = $now->copy()->addSeconds(4);
                    $updates['sync_overtime_until'] = null;
                    DB::table('watch_party_members')->where('room_id', $room->id)->update([
                        'buffered_seconds' => 0,
                        'is_ready' => false,
                        'updated_at' => $now,
                    ]);
                } else {
                    $updates['phase'] = 'playing';
                    $updates['sync_lock_until'] = null;
                    $updates['sync_overtime_until'] = null;
                }
                break;

            case 'change_episode':
                if (! empty($validated['workId'])) {
                    $updates['work_id'] = strtolower($validated['workId']);
                }
                $updates['episode_id'] = isset($validated['episodeId']) ? strtolower($validated['episodeId']) : $room->episode_id;
                $updates['episode_number'] = $validated['episodeNumber'] ?? $room->episode_number;
                $updates['status'] = $room->mode === 'live_launch' ? 'playing' : 'paused';
                $updates['phase'] = 'stabilizing';
                $updates['sync_lock_until'] = $now->copy()->addSeconds(12);
                $updates['sync_overtime_until'] = null;
                $updates['playback_position_seconds'] = 0;
                $updates['live_edge_seconds'] = 0;
                DB::table('watch_party_members')->where('room_id', $room->id)->update([
                    'buffered_seconds' => 0,
                    'is_ready' => false,
                    'updated_at' => $now,
                ]);
                break;

            case 'episode_ended':
                if ($room->mode === 'live_launch') {
                    $updates['status'] = 'ended';
                    $updates['phase'] = 'ended';
                } else {
                    $updates['status'] = 'paused';
                    $updates['phase'] = 'waiting';
                    $updates['sync_lock_until'] = null;
                    $updates['playback_position_seconds'] = 0;
                }
                break;

            case 'end':
                $updates['status'] = 'ended';
                $updates['phase'] = 'ended';
                $updates['sync_lock_until'] = null;
                break;
        }

        DB::table('watch_party_rooms')->where('id', $room->id)->update($updates);
        $updated = DB::table('watch_party_rooms')->where('id', $room->id)->first();
        $formatted = $this->formatRoomState($updated, (int) $user->id, 0);

        $eventName = $updated->status === 'ended' ? 'watch_party.ended' : 'watch_party.updated';
        $broadcastPayload = $this->sanitizeForBroadcast($formatted);
        try {
            broadcast(new WatchPartyUpdated($updated->code, $broadcastPayload))->toOthers();
        } catch (\Throwable) {
        }
        app(RealtimeEventStore::class)->publish('room:'.strtoupper($updated->code), $eventName, [
            'room' => $broadcastPayload,
        ]);

        return response()->json([
            'status' => 'ok',
            'room' => $formatted,
        ]);
    }

    public function sendMessage(Request $request, string $code): JsonResponse
    {
        [$user, $error] = $this->requirePlusUser();
        if ($error !== null) {
            return $error;
        }

        $room = DB::table('watch_party_rooms')->where('code', strtoupper($code))->first();
        if (! $room || $room->status === 'ended') {
            return response()->json(['error' => 'room_not_found'], 404);
        }

        $isLeader = $room->leader_user_id !== null && (int) $room->leader_user_id === (int) $user->id;
        $leaderRule = $room->leader_user_id !== null
            ? DB::table('watch_party_leader_rules')
                ->where('leader_user_id', $room->leader_user_id)
                ->where('target_user_id', $user->id)
                ->first()
            : null;
        $memberRow = DB::table('watch_party_members')
            ->where('room_id', $room->id)
            ->where('user_id', $user->id)
            ->first();
        if (! $isLeader && ! $memberRow) {
            return response()->json([
                'error' => 'not_a_room_member',
                'message' => 'Entre na sala antes de enviar mensagens.',
            ], 403);
        }
        if (! $isLeader && (($memberRow && ! empty($memberRow->banned_at)) || ($leaderRule && ! empty($leaderRule->banned_at)))) {
            return response()->json(['error' => 'banned_from_room', 'message' => 'Você foi banido desta sala.'], 403);
        }
        if ($memberRow && ! empty($memberRow->muted_until) && Carbon::parse($memberRow->muted_until)->isFuture()) {
            $rem = (int) now()->diffInSeconds(Carbon::parse($memberRow->muted_until));

            return response()->json([
                'error' => 'chat_timeout',
                'message' => "Você está em timeout no chat ({$rem}s restantes).",
            ], 403);
        }

        $validated = $request->validate([
            'body' => ['required', 'string', 'min:1', 'max:500'],
        ]);

        $now = now();
        $id = DB::table('watch_party_messages')->insertGetId([
            'room_id' => $room->id,
            'user_id' => $user->id,
            'body' => trim($validated['body']),
            'created_at' => $now,
        ]);

        $messagePayload = [
            'id' => (int) $id,
            'userId' => (int) $user->id,
            'userName' => $user->name,
            'userHandle' => $user->handle,
            'body' => trim($validated['body']),
            'createdAt' => $now->toIso8601String(),
        ];

        try {
            broadcast(new WatchPartyMessageSent($room->code, $messagePayload))->toOthers();
        } catch (\Throwable) {
        }
        app(RealtimeEventStore::class)->publish('room:'.strtoupper($room->code), 'watch_party.message', [
            'message' => $messagePayload,
        ]);

        return response()->json([
            'message' => $messagePayload,
        ], 201);
    }

    public function forceStart(Request $request, string $code): JsonResponse
    {
        [$user, $error] = $this->requirePlusUser();
        if ($error !== null) {
            return $error;
        }

        $room = DB::table('watch_party_rooms')->where('code', strtoupper($code))->first();
        if (! $room || $room->status === 'ended') {
            return response()->json(['error' => 'room_not_found'], 404);
        }

        $isLeader = $room->leader_user_id !== null && (int) $room->leader_user_id === (int) $user->id;
        $isMod = DB::table('watch_party_members')
            ->where('room_id', $room->id)
            ->where('user_id', $user->id)
            ->where('role', 'moderator')
            ->whereNull('banned_at')
            ->exists();

        if (! $isLeader && ! $isMod) {
            return response()->json(['error' => 'forbidden', 'message' => 'Apenas o líder ou moderador pode liberar o sync.'], 403);
        }

        $now = now();
        $playNow = $request->boolean('play', false);
        DB::table('watch_party_rooms')->where('id', $room->id)->update([
            'status' => $playNow ? 'playing' : 'paused',
            'phase' => 'playing',
            'sync_lock_until' => null,
            'sync_overtime_until' => null,
            'playback_updated_at' => $now,
            'updated_at' => $now,
        ]);

        $room = DB::table('watch_party_rooms')->where('id', $room->id)->first();
        $formatted = $this->formatRoomState($room, (int) $user->id, 0);
        $broadcastPayload = $this->sanitizeForBroadcast($formatted);
        try {
            broadcast(new WatchPartyUpdated($room->code, $broadcastPayload))->toOthers();
        } catch (\Throwable) {
        }
        app(RealtimeEventStore::class)->publish('room:'.strtoupper($room->code), 'watch_party.updated', [
            'room' => $broadcastPayload,
        ]);

        return response()->json(['status' => 'ok', 'room' => $formatted]);
    }

    public function moderate(Request $request, string $code): JsonResponse
    {
        [$user, $error] = $this->requirePlusUser();
        if ($error !== null) {
            return $error;
        }

        $room = DB::table('watch_party_rooms')->where('code', strtoupper($code))->first();
        if (! $room || $room->status === 'ended') {
            return response()->json(['error' => 'room_not_found'], 404);
        }

        $validated = $request->validate([
            'targetUserId' => ['required', 'integer'],
            'action' => ['required', 'string', 'in:promote_mod,demote_mod,timeout,kick,ban'],
            'minutes' => ['nullable', 'integer', 'min:1', 'max:120'],
        ]);

        $targetUserId = (int) $validated['targetUserId'];
        $action = (string) $validated['action'];
        $isLeader = $room->leader_user_id !== null && (int) $room->leader_user_id === (int) $user->id;
        $isMod = DB::table('watch_party_members')
            ->where('room_id', $room->id)
            ->where('user_id', $user->id)
            ->where('role', 'moderator')
            ->whereNull('banned_at')
            ->exists();

        if (! $isLeader && ! $isMod) {
            return response()->json(['error' => 'forbidden', 'message' => 'Sem permissão de moderação.'], 403);
        }
        if (in_array($action, ['promote_mod', 'demote_mod'], true) && ! $isLeader) {
            return response()->json(['error' => 'forbidden', 'message' => 'Apenas o líder pode gerenciar moderadores.'], 403);
        }
        if ($targetUserId === (int) $user->id || ($room->leader_user_id !== null && $targetUserId === (int) $room->leader_user_id)) {
            return response()->json(['error' => 'invalid_target', 'message' => 'Não é possível moderar o líder da sala.'], 422);
        }

        $targetMember = DB::table('watch_party_members')
            ->where('room_id', $room->id)
            ->where('user_id', $targetUserId)
            ->first();
        if (! $targetMember) {
            return response()->json(['error' => 'member_not_found'], 404);
        }
        if (! $isLeader && $targetMember->role === 'moderator') {
            return response()->json(['error' => 'forbidden', 'message' => 'Moderador não pode punir outro moderador.'], 403);
        }

        $now = now();
        $leaderId = $room->leader_user_id !== null ? (int) $room->leader_user_id : null;
        if ($action === 'promote_mod') {
            DB::table('watch_party_members')->where('id', $targetMember->id)->update(['role' => 'moderator', 'updated_at' => $now]);
            if ($leaderId !== null) {
                DB::table('watch_party_leader_rules')->updateOrInsert(
                    ['leader_user_id' => $leaderId, 'target_user_id' => $targetUserId],
                    ['is_moderator' => true, 'updated_at' => $now, 'created_at' => $now]
                );
            }
        } elseif ($action === 'demote_mod') {
            DB::table('watch_party_members')->where('id', $targetMember->id)->update(['role' => 'member', 'updated_at' => $now]);
            if ($leaderId !== null) {
                DB::table('watch_party_leader_rules')->updateOrInsert(
                    ['leader_user_id' => $leaderId, 'target_user_id' => $targetUserId],
                    ['is_moderator' => false, 'updated_at' => $now, 'created_at' => $now]
                );
            }
        } elseif ($action === 'timeout') {
            $minutes = (int) ($validated['minutes'] ?? 5);
            $mutedUntil = $now->copy()->addMinutes($minutes);
            DB::table('watch_party_members')->where('id', $targetMember->id)->update([
                'muted_until' => $mutedUntil,
                'updated_at' => $now,
            ]);
            if ($leaderId !== null) {
                DB::table('watch_party_leader_rules')->updateOrInsert(
                    ['leader_user_id' => $leaderId, 'target_user_id' => $targetUserId],
                    ['muted_until' => $mutedUntil, 'updated_at' => $now, 'created_at' => $now]
                );
            }
        } elseif ($action === 'kick') {
            DB::table('watch_party_members')->where('id', $targetMember->id)->delete();
        } elseif ($action === 'ban') {
            DB::table('watch_party_members')->where('id', $targetMember->id)->update([
                'banned_at' => $now,
                'role' => 'member',
                'updated_at' => $now,
            ]);
            if ($leaderId !== null) {
                DB::table('watch_party_leader_rules')->updateOrInsert(
                    ['leader_user_id' => $leaderId, 'target_user_id' => $targetUserId],
                    ['banned_at' => $now, 'is_moderator' => false, 'updated_at' => $now, 'created_at' => $now]
                );
            }
        }

        if (in_array($action, ['kick', 'ban', 'timeout'], true)) {
            app(RealtimeEventStore::class)->publish('room:'.strtoupper($room->code), 'watch_party.moderated', [
                'targetUserId' => $targetUserId,
                'action' => $action,
                'minutes' => (int) ($validated['minutes'] ?? 5),
            ]);
        }

        $formatted = $this->formatRoomState($room, (int) $user->id, 0);
        $broadcastPayload = $this->sanitizeForBroadcast($formatted);
        try {
            broadcast(new WatchPartyUpdated($room->code, $broadcastPayload))->toOthers();
        } catch (\Throwable) {
        }
        app(RealtimeEventStore::class)->publish('room:'.strtoupper($room->code), 'watch_party.updated', [
            'room' => $broadcastPayload,
        ]);

        return response()->json(['status' => 'ok', 'room' => $formatted]);
    }

    public function leave(Request $request, string $code): JsonResponse
    {
        [$user, $error] = $this->requirePlusUser();
        if ($error !== null) {
            return $error;
        }

        $room = DB::table('watch_party_rooms')->where('code', strtoupper($code))->first();
        if (! $room || $room->status === 'ended') {
            return response()->json(['error' => 'room_not_found'], 404);
        }

        DB::table('watch_party_members')
            ->where('room_id', $room->id)
            ->where('user_id', $user->id)
            ->delete();

        if ($room->leader_user_id !== null && (int) $room->leader_user_id === (int) $user->id) {
            DB::table('watch_party_rooms')->where('id', $room->id)->update([
                'status' => 'ended',
                'phase' => 'ended',
                'sync_lock_until' => null,
                'updated_at' => now(),
            ]);
            app(RealtimeEventStore::class)->publish('room:'.strtoupper($room->code), 'watch_party.ended', [
                'code' => $room->code,
                'reason' => 'leader_left',
            ]);
        } else {
            app(RealtimeEventStore::class)->publish('room:'.strtoupper($room->code), 'watch_party.updated', [
                'room' => $this->sanitizeForBroadcast($this->formatRoomState($room, (int) $user->id, 0)),
            ]);
        }

        return response()->json(['status' => 'left']);
    }

    private const TARGET_BUFFER_SECONDS = 15;

    private const OVERTIME_STAGE_1_SECONDS = 300; // +5 min

    private const OVERTIME_STAGE_2_SECONDS = 600; // +10 min total max

    private function findRoom(string $code): ?object
    {
        return DB::table('watch_party_rooms')
            ->where('code', strtoupper(trim($code)))
            ->first();
    }

    public function reportBuffer(Request $request, string $code): JsonResponse
    {
        [$user, $error] = $this->requirePlusUser();
        if ($error !== null) {
            return $error;
        }

        $room = $this->findRoom($code);
        if (! $room || $room->status === 'ended') {
            return response()->json(['error' => 'room_not_found'], 404);
        }

        $buffered = max(0, min(7200, (int) $request->input('bufferedSeconds', 0)));
        $isReady = $buffered >= self::TARGET_BUFFER_SECONDS;
        $now = now();

        $prev = DB::table('watch_party_members')
            ->where('room_id', $room->id)
            ->where('user_id', $user->id)
            ->first();
        $isLeader = $room->leader_user_id !== null && (int) $room->leader_user_id === (int) $user->id;
        if (! $isLeader && (! $prev || ! empty($prev->banned_at))) {
            return response()->json(['error' => 'not_a_room_member'], 403);
        }
        $prevBuffered = (int) ($prev->buffered_seconds ?? 0);
        $prevReady = (bool) ($prev->is_ready ?? false);

        DB::table('watch_party_members')
            ->where('room_id', $room->id)
            ->where('user_id', $user->id)
            ->update([
                'buffered_seconds' => $buffered,
                'is_ready' => $isReady,
                'last_seen_at' => $now,
                'updated_at' => $now,
            ]);

        $broadcasted = false;
        if (in_array((string) ($room->phase ?? ''), ['stabilizing', 'overtime'], true)) {
            $unreadyCount = DB::table('watch_party_members')
                ->where('room_id', $room->id)
                ->whereNull('banned_at')
                ->where('last_seen_at', '>=', $now->copy()->subSeconds(45))
                ->where('buffered_seconds', '<', self::TARGET_BUFFER_SECONDS)
                ->count();

            if ($unreadyCount === 0) {
                $nextStatus = $room->mode === 'live_launch' ? 'playing' : 'paused';
                DB::table('watch_party_rooms')->where('id', $room->id)->update([
                    'status' => $nextStatus,
                    'phase' => 'playing',
                    'sync_lock_until' => null,
                    'sync_overtime_until' => null,
                    'playback_updated_at' => $now,
                    'updated_at' => $now,
                ]);
                $room = $this->findRoom($code);
                if ($room) {
                    $formatted = $this->sanitizeForBroadcast($this->formatRoomState($room, (int) $user->id, 0));
                    try {
                        broadcast(new WatchPartyUpdated($room->code, $formatted))->toOthers();
                    } catch (\Throwable) {
                    }
                    app(RealtimeEventStore::class)->publish('room:'.strtoupper($room->code), 'watch_party.updated', [
                        'room' => $formatted,
                    ]);
                    $broadcasted = true;
                }
            }
        }

        $fresh = $this->findRoom($code);
        if (! $broadcasted && $fresh && ($prevReady !== $isReady || abs($buffered - $prevBuffered) >= 5)) {
            app(RealtimeEventStore::class)->publish('room:'.strtoupper($fresh->code), 'watch_party.updated', [
                'room' => $this->sanitizeForBroadcast($this->formatRoomState($fresh, (int) $user->id, 0)),
            ]);
        }

        return response()->json([
            'room' => $fresh ? $this->formatRoomState($fresh, (int) $user->id, 0) : null,
        ]);
    }

    public function peers(Request $request, string $code): JsonResponse
    {
        [$user, $error] = $this->requirePlusUser();
        if ($error !== null) {
            return $error;
        }

        $room = $this->findRoom($code);
        if (! $room || $room->status === 'ended') {
            return response()->json(['error' => 'room_not_found'], 404);
        }

        $isLeader = $room->leader_user_id !== null && (int) $room->leader_user_id === (int) $user->id;
        if (! $isLeader) {
            $isMember = DB::table('watch_party_members')
                ->where('room_id', $room->id)
                ->where('user_id', $user->id)
                ->whereNull('banned_at')
                ->exists();
            if (! $isMember) {
                return response()->json(['error' => 'not_a_room_member'], 403);
            }
        }

        $cacheKey = 'wp:peers:'.strtoupper($room->code);
        $subsCacheKey = 'wp:subs:'.strtoupper($room->code);
        $existing = Cache::get($cacheKey, []);
        if (! is_array($existing)) {
            $existing = [];
        }
        $existingSubs = Cache::get($subsCacheKey, []);
        if (! is_array($existingSubs)) {
            $existingSubs = [];
        }

        if ($request->isMethod('post')) {
            $incoming = $request->input('peers', []);
            if (is_array($incoming)) {
                foreach ($incoming as $peer) {
                    if (! is_string($peer)) {
                        continue;
                    }
                    $peer = trim($peer);
                    if (preg_match('/^[0-9a-fA-F:\.\[\]]+:\d{2,5}$/', $peer)) {
                        $existing[$peer] = time();
                    }
                }
                if (count($existing) > 80) {
                    arsort($existing);
                    $existing = array_slice($existing, 0, 80, true);
                }
                Cache::put($cacheKey, $existing, now()->addMinutes(10));
            }

            $incomingSubs = $request->input('subtitles', []);
            if (is_array($incomingSubs)) {
                foreach ($incomingSubs as $sub) {
                    if (! is_array($sub)) {
                        continue;
                    }
                    $url = trim((string) ($sub['url'] ?? ''));
                    if ($url === '' || ! str_starts_with(strtolower($url), 'https://')) {
                        continue;
                    }
                    $existingSubs[$url] = [
                        'url' => $url,
                        'lang' => substr(trim((string) ($sub['lang'] ?? 'und')), 0, 16),
                        'label' => substr(trim((string) ($sub['label'] ?? 'Legenda')), 0, 80),
                    ];
                }
                if (count($existingSubs) > 30) {
                    $existingSubs = array_slice($existingSubs, -30, 30, true);
                }
                Cache::put($subsCacheKey, $existingSubs, now()->addMinutes(10));
            }
        }

        return response()->json([
            'peers' => array_keys($existing),
            'subtitles' => array_values($existingSubs),
        ]);
    }

    /**
     * @param  array<string, mixed>  $room
     * @return array<string, mixed>
     */
    private function sanitizeForBroadcast(array $room): array
    {
        unset($room['isLeader'], $room['isModerator']);

        return $room;
    }

    private function upsertMember(int $roomId, int $userId, string $role, bool $isReady): void
    {
        $now = now();
        DB::table('watch_party_members')->upsert(
            [[
                'room_id' => $roomId,
                'user_id' => $userId,
                'role' => $role,
                'is_ready' => $isReady,
                'last_seen_at' => $now,
                'created_at' => $now,
                'updated_at' => $now,
            ]],
            ['room_id', 'user_id'],
            ['role', 'is_ready', 'last_seen_at', 'updated_at']
        );
    }

    /**
     * @return array{effectivePositionSeconds: float, liveLocked: bool, liveEdgeSeconds: float, effectiveStatus: string}
     */
    private function computeLiveState(object $room, Carbon $now): array
    {
        $basePos = (float) ($room->playback_position_seconds ?? 0);
        $elapsed = 0.0;
        if ($room->status === 'playing' && ! empty($room->playback_updated_at)) {
            $elapsed = max(0.0, Carbon::parse($room->playback_updated_at)->diffInMilliseconds($now, false) / 1000.0);
        }
        $effective = $basePos + $elapsed;
        $effectiveStatus = (string) $room->status;

        $liveLocked = false;
        $liveEdge = max((float) ($room->live_edge_seconds ?? 0), $effective);

        if ($room->mode === 'live_launch' && ! empty($room->launch_at)) {
            $liveStartsAt = Carbon::parse($room->launch_at)->addMinutes(5);
            if ($now->greaterThanOrEqualTo($liveStartsAt)) {
                // TV ao vivo controlada pelo relógio simulado do Anirium: trava exatamente no liveEdgeSeconds
                $liveLocked = true;
                $sinceLive = max(0.0, (float) $liveStartsAt->diffInSeconds($now, false));
                $liveEdge = max($liveEdge, $sinceLive);
                $effective = $liveEdge;
                $effectiveStatus = 'playing';
            }
        }

        return [
            'effectivePositionSeconds' => round($effective, 2),
            'liveLocked' => $liveLocked,
            'liveEdgeSeconds' => round($liveEdge, 2),
            'effectiveStatus' => $effectiveStatus,
        ];
    }

    private function formatRoomState(object $room, int $viewerUserId, int $afterMessageId): array
    {
        $now = now();
        $live = $this->computeLiveState($room, $now);

        $leaderHandle = null;
        if ($room->leader_user_id !== null) {
            $leaderHandle = DB::table('users')->where('id', $room->leader_user_id)->value('handle');
        }

        $members = DB::table('watch_party_members as m')
            ->leftJoin('users as u', 'u.id', '=', 'm.user_id')
            ->where('m.room_id', $room->id)
            ->whereNull('m.banned_at')
            ->where('m.last_seen_at', '>=', $now->copy()->subSeconds(45))
            ->select(['m.user_id', 'm.role', 'm.is_ready', 'm.buffered_seconds', 'm.muted_until', 'u.name', 'u.handle'])
            ->get();

        $messagesQuery = DB::table('watch_party_messages as msg')
            ->leftJoin('users as u', 'u.id', '=', 'msg.user_id')
            ->where('msg.room_id', $room->id)
            ->select(['msg.id', 'msg.user_id', 'u.name', 'u.handle', 'msg.body', 'msg.created_at'])
            ->orderBy('msg.id');

        if ($afterMessageId > 0) {
            $messagesQuery->where('msg.id', '>', $afterMessageId);
        }

        $messages = $messagesQuery->limit(100)->get()->map(fn ($m) => [
            'id' => (int) $m->id,
            'userId' => (int) $m->user_id,
            'userName' => $m->name,
            'userHandle' => $m->handle,
            'body' => $m->body,
            'createdAt' => $m->created_at,
        ])->values();

        $syncLockUntil = ! empty($room->sync_lock_until) ? Carbon::parse($room->sync_lock_until) : null;
        $overtimeUntil = ! empty($room->sync_overtime_until) ? Carbon::parse($room->sync_overtime_until) : null;
        $effectiveSyncUntil = $syncLockUntil;
        $syncRemainingSeconds = ($syncLockUntil && $now->lessThan($syncLockUntil))
            ? (int) $now->diffInSeconds($syncLockUntil)
            : 0;
        $phase = (string) ($room->phase ?? 'playing');
        $minBufferedSeconds = $members->isNotEmpty()
            ? (int) $members->min(fn ($m) => (int) ($m->buffered_seconds ?? 0))
            : 0;
        $allBufferedReady = $members->isNotEmpty()
            && $members->every(fn ($m) => (int) ($m->buffered_seconds ?? 0) >= self::TARGET_BUFFER_SECONDS);

        $overtimeStage = 0;
        if ($room->status === 'ended') {
            $phase = 'ended';
        } elseif ($phase === 'stabilizing' && $syncRemainingSeconds <= 0) {
            if ($members->isNotEmpty() && ! $allBufferedReady && $syncLockUntil) {
                $stage1Limit = $syncLockUntil->copy()->addSeconds(self::OVERTIME_STAGE_1_SECONDS);
                $stage2Limit = $syncLockUntil->copy()->addSeconds(self::OVERTIME_STAGE_2_SECONDS);

                if (! $overtimeUntil) {
                    $overtimeUntil = $stage1Limit;
                    DB::table('watch_party_rooms')->where('id', $room->id)->update([
                        'sync_overtime_until' => $overtimeUntil,
                        'updated_at' => $now,
                    ]);
                } elseif ($now->greaterThanOrEqualTo($stage1Limit) && $overtimeUntil->lessThan($stage2Limit) && $minBufferedSeconds > 0) {
                    // Torrent lento mas progredindo: estende para estágio 2 (+10 min máx.)
                    $overtimeUntil = $stage2Limit;
                    DB::table('watch_party_rooms')->where('id', $room->id)->update([
                        'sync_overtime_until' => $overtimeUntil,
                        'updated_at' => $now,
                    ]);
                }

                if ($now->lessThan($overtimeUntil)) {
                    $phase = 'overtime';
                    $overtimeStage = $overtimeUntil->greaterThan($stage1Limit) ? 2 : 1;
                    $effectiveSyncUntil = $overtimeUntil;
                    $syncRemainingSeconds = (int) $now->diffInSeconds($overtimeUntil);
                } else {
                    $phase = 'playing';
                    $effectiveSyncUntil = null;
                    $syncRemainingSeconds = 0;
                    $nextStatus = $room->mode === 'live_launch' ? 'playing' : 'paused';
                    $live['effectiveStatus'] = $nextStatus;
                    DB::table('watch_party_rooms')->where('id', $room->id)->update([
                        'status' => $nextStatus,
                        'phase' => 'playing',
                        'sync_lock_until' => null,
                        'sync_overtime_until' => null,
                        'playback_updated_at' => $now,
                        'updated_at' => $now,
                    ]);
                }
            } else {
                $phase = 'playing';
                $effectiveSyncUntil = null;
                $syncRemainingSeconds = 0;
                $nextStatus = $room->mode === 'live_launch' ? 'playing' : 'paused';
                $live['effectiveStatus'] = $nextStatus;
                DB::table('watch_party_rooms')->where('id', $room->id)->update([
                    'status' => $nextStatus,
                    'phase' => 'playing',
                    'sync_lock_until' => null,
                    'sync_overtime_until' => null,
                    'playback_updated_at' => $now,
                    'updated_at' => $now,
                ]);
            }
        }

        $resolvedEpisodeId = $room->episode_id;
        if (empty($resolvedEpisodeId) && ! empty($room->work_id) && $room->episode_number !== null) {
            $resolvedEpisodeId = DB::table('catalog_episodes')
                ->where('work_id', $room->work_id)
                ->where('number', (int) $room->episode_number)
                ->value('id');
        }

        return [
            'code' => $room->code,
            'mode' => $room->mode,
            'status' => $live['effectiveStatus'],
            'phase' => $phase,
            'isOvertime' => $phase === 'overtime',
            'overtimeStage' => $overtimeStage,
            'canLeaveFromOverlay' => $overtimeStage >= 1,
            'targetBufferSeconds' => self::TARGET_BUFFER_SECONDS,
            'minBufferedSeconds' => $minBufferedSeconds,
            'syncLockUntil' => $effectiveSyncUntil?->toIso8601String(),
            'syncRemainingSeconds' => $syncRemainingSeconds,
            'serverTimeMs' => $serverTimeMs = (int) round(microtime(true) * 1000),
            'seq' => $serverTimeMs,
            'workId' => $room->work_id,
            'episodeId' => $resolvedEpisodeId,
            'episodeNumber' => $room->episode_number !== null ? (int) $room->episode_number : null,
            'leaderUserId' => $room->leader_user_id !== null ? (int) $room->leader_user_id : null,
            'leaderHandle' => $leaderHandle,
            'isLeader' => $room->leader_user_id !== null && (int) $room->leader_user_id === $viewerUserId,
            'isModerator' => $members->contains(fn ($m) => (int) $m->user_id === $viewerUserId && $m->role === 'moderator'),
            'hasPassword' => ! empty($room->password_hash),
            'effectivePositionSeconds' => $live['effectivePositionSeconds'],
            'liveLocked' => $live['liveLocked'],
            'liveEdgeSeconds' => $live['liveEdgeSeconds'],
            'membersCount' => $members->count(),
            'readyCount' => $members->where('is_ready', true)->count(),
            'members' => $members->map(fn ($m) => [
                'userId' => (int) $m->user_id,
                'name' => $m->name,
                'handle' => $m->handle,
                'role' => $m->role,
                'isReady' => (bool) $m->is_ready,
                'bufferedSeconds' => (int) ($m->buffered_seconds ?? 0),
                'mutedUntil' => $m->muted_until,
            ])->values(),
            'messages' => $messages,
        ];
    }
}
