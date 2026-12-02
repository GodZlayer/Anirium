<?php

use App\Models\User;
use Illuminate\Support\Facades\Broadcast;
use Illuminate\Support\Facades\DB;

Broadcast::channel('App.Models.User.{id}', function (User $user, int $id): bool {
    return (int) $user->id === $id;
});

Broadcast::channel('watch-party.{code}', function (User $user, string $code): array|bool {
    if (! $user->hasActiveAniriumPlus()) {
        return false;
    }

    $room = DB::table('watch_party_rooms')
        ->where('code', strtoupper(trim($code)))
        ->where('status', '!=', 'ended')
        ->first(['id', 'leader_user_id']);

    if (! $room) {
        return false;
    }

    $isLeader = $room->leader_user_id !== null && (int) $room->leader_user_id === (int) $user->id;
    if (! $isLeader) {
        $isMember = DB::table('watch_party_members')
            ->where('room_id', $room->id)
            ->where('user_id', $user->id)
            ->whereNull('banned_at')
            ->exists();

        if (! $isMember) {
            return false;
        }
    }

    return [
        'id' => (int) $user->id,
        'name' => (string) $user->name,
        'handle' => $user->handle,
    ];
});
