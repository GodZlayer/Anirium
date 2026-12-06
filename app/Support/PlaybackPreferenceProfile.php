<?php

namespace App\Support;

use Illuminate\Support\Facades\DB;

class PlaybackPreferenceProfile
{
    /** @var list<string> */
    private const ALLOWED_QUALITIES = ['4k', '2160p', '1440p', '1080p', '720p', '480p', '360p'];

    /** @var list<string> */
    private const ALLOWED_SUB_MODES = ['auto', 'full', 'complementary', 'off'];

    /**
     * Strictly rejects any string that resembles a URL, magnet link, path, or 40-hex infoHash.
     */
    public static function isCleanLanguageCode(mixed $value): bool
    {
        if (! is_string($value)) {
            return false;
        }
        $trimmed = trim($value);

        return $trimmed !== ''
            && strlen($trimmed) <= 12
            && preg_match('/^[a-z]{2,3}(?:-[a-z0-9]{2,8})?$/i', $trimmed) === 1;
    }

    public static function sanitizeAddonId(mixed $value, array $authorizedAddonIds): ?string
    {
        if (! is_string($value)) {
            return null;
        }
        $id = trim($value);
        if ($id === '' || strlen($id) > 100) {
            return null;
        }
        if (
            str_contains($id, '://')
            || str_contains($id, 'magnet:')
            || str_contains($id, '/')
            || str_contains($id, '\\')
            || preg_match('/^[a-f0-9]{40}$/i', $id) === 1
        ) {
            return null;
        }
        if (preg_match('/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,99}$/', $id) !== 1) {
            return null;
        }
        if ($authorizedAddonIds !== [] && ! in_array($id, $authorizedAddonIds, true)) {
            return null;
        }

        return $id;
    }

    /**
     * @param  array<string, mixed>  $input
     * @param  list<string>  $authorizedAddonIds
     * @return array<string, mixed>
     */
    public static function sanitizeWorkProfile(array $input, array $authorizedAddonIds = []): array
    {
        $clean = [];
        if (isset($input['audioLang']) && self::isCleanLanguageCode($input['audioLang'])) {
            $clean['audioLang'] = strtolower(trim((string) $input['audioLang']));
        }
        if (isset($input['fallbackAudioLang']) && self::isCleanLanguageCode($input['fallbackAudioLang'])) {
            $clean['fallbackAudioLang'] = strtolower(trim((string) $input['fallbackAudioLang']));
        }
        if (isset($input['subLang']) && self::isCleanLanguageCode($input['subLang'])) {
            $clean['subLang'] = strtolower(trim((string) $input['subLang']));
        }
        if (isset($input['subMode']) && is_string($input['subMode'])) {
            $mode = strtolower(trim($input['subMode']));
            if (in_array($mode, self::ALLOWED_SUB_MODES, true)) {
                $clean['subMode'] = $mode;
            }
        }
        if (isset($input['quality']) && is_string($input['quality'])) {
            $q = strtolower(trim($input['quality']));
            if (in_array($q, self::ALLOWED_QUALITIES, true)) {
                $clean['quality'] = $q;
            }
        }
        if (isset($input['preferredAddonIds']) && is_array($input['preferredAddonIds'])) {
            $addons = [];
            foreach ($input['preferredAddonIds'] as $candidate) {
                $id = self::sanitizeAddonId($candidate, $authorizedAddonIds);
                if ($id !== null && ! in_array($id, $addons, true)) {
                    $addons[] = $id;
                }
                if (count($addons) >= 8) {
                    break;
                }
            }
            if ($addons !== []) {
                $clean['preferredAddonIds'] = $addons;
            }
        }

        return $clean;
    }

    /**
     * @param  array<string, mixed>  $input
     * @param  list<string>  $authorizedAddonIds
     * @return array<string, mixed>
     */
    public static function sanitizeAccountProfile(array $input, array $authorizedAddonIds = []): array
    {
        $clean = [];
        if (isset($input['primaryAudioLang']) && self::isCleanLanguageCode($input['primaryAudioLang'])) {
            $clean['primaryAudioLang'] = strtolower(trim((string) $input['primaryAudioLang']));
        } elseif (isset($input['audioLang']) && self::isCleanLanguageCode($input['audioLang'])) {
            $clean['primaryAudioLang'] = strtolower(trim((string) $input['audioLang']));
        }

        if (isset($input['secondaryAudioLang']) && self::isCleanLanguageCode($input['secondaryAudioLang'])) {
            $clean['secondaryAudioLang'] = strtolower(trim((string) $input['secondaryAudioLang']));
        } elseif (isset($input['fallbackAudioLang']) && self::isCleanLanguageCode($input['fallbackAudioLang'])) {
            $clean['secondaryAudioLang'] = strtolower(trim((string) $input['fallbackAudioLang']));
        }

        if (isset($input['primarySubLang']) && self::isCleanLanguageCode($input['primarySubLang'])) {
            $clean['primarySubLang'] = strtolower(trim((string) $input['primarySubLang']));
        } elseif (isset($input['subLang']) && self::isCleanLanguageCode($input['subLang'])) {
            $clean['primarySubLang'] = strtolower(trim((string) $input['subLang']));
        }

        if (isset($input['subMode']) && is_string($input['subMode'])) {
            $mode = strtolower(trim($input['subMode']));
            if (in_array($mode, self::ALLOWED_SUB_MODES, true)) {
                $clean['subMode'] = $mode;
            }
        }
        if (isset($input['quality']) && is_string($input['quality'])) {
            $q = strtolower(trim($input['quality']));
            if (in_array($q, self::ALLOWED_QUALITIES, true)) {
                $clean['quality'] = $q;
            }
        }
        foreach (['autoSkipOp', 'autoSkipEd', 'autoNextEpisode'] as $boolKey) {
            if (array_key_exists($boolKey, $input)) {
                $clean[$boolKey] = (bool) $input[$boolKey];
            }
        }

        if (isset($input['tier0Addons']) && is_array($input['tier0Addons'])) {
            $entries = [];
            foreach ($input['tier0Addons'] as $row) {
                if (! is_array($row)) {
                    continue;
                }
                $addonId = self::sanitizeAddonId($row['addonId'] ?? null, $authorizedAddonIds);
                if ($addonId === null) {
                    continue;
                }
                $langs = [];
                if (isset($row['langs']) && is_array($row['langs'])) {
                    foreach ($row['langs'] as $lang) {
                        if (self::isCleanLanguageCode($lang)) {
                            $l = strtolower(trim((string) $lang));
                            if (! in_array($l, $langs, true)) {
                                $langs[] = $l;
                            }
                        }
                    }
                }
                $entries[$addonId] = [
                    'addonId' => $addonId,
                    'langs' => array_slice($langs, 0, 8),
                    'score' => max(0, min(100, (int) ($row['score'] ?? 50))),
                    'samples' => max(1, min(10000, (int) ($row['samples'] ?? 1))),
                ];
                if (count($entries) >= 12) {
                    break;
                }
            }
            if ($entries !== []) {
                usort($entries, fn (array $a, array $b): int => $b['score'] <=> $a['score']);
                $clean['tier0Addons'] = array_values($entries);
            }
        }

        return $clean;
    }

    /**
     * @param  list<string>  $authorizedAddonIds
     * @return array<string, mixed>
     */
    public static function forUser(?object $user, array $authorizedAddonIds = []): array
    {
        if (! $user || empty($user->playback_profile)) {
            return [];
        }
        $decoded = is_array($user->playback_profile)
            ? $user->playback_profile
            : json_decode((string) $user->playback_profile, true);

        return is_array($decoded) ? self::sanitizeAccountProfile($decoded, $authorizedAddonIds) : [];
    }

    /**
     * @param  list<string>  $authorizedAddonIds
     * @return array<string, mixed>
     */
    public static function forWork(?object $user, string $workId, array $authorizedAddonIds = []): array
    {
        if (! $user || $workId === '') {
            return [];
        }
        $accountProfile = self::forUser($user, $authorizedAddonIds);
        $pref = DB::table('user_entity_preferences')
            ->where('user_id', $user->id)
            ->where('target_type', 'work')
            ->where(function ($q) use ($workId): void {
                $q->where('target_id', $workId)->orWhere('entity_id', $workId);
            })
            ->first(['metadata']);

        $workProfile = [];
        if ($pref && ! empty($pref->metadata)) {
            $meta = json_decode((string) $pref->metadata, true);
            if (is_array($meta) && isset($meta['playback_profile']) && is_array($meta['playback_profile'])) {
                $workProfile = self::sanitizeWorkProfile($meta['playback_profile'], $authorizedAddonIds);
            }
        }

        // Fall back to account-level habits when a work has not been watched before.
        if (! isset($workProfile['audioLang']) && isset($accountProfile['primaryAudioLang'])) {
            $workProfile['audioLang'] = $accountProfile['primaryAudioLang'];
        }
        if (! isset($workProfile['fallbackAudioLang']) && isset($accountProfile['secondaryAudioLang'])) {
            $workProfile['fallbackAudioLang'] = $accountProfile['secondaryAudioLang'];
        }
        if (! isset($workProfile['subLang']) && isset($accountProfile['primarySubLang'])) {
            $workProfile['subLang'] = $accountProfile['primarySubLang'];
        }
        if (! isset($workProfile['subMode']) && isset($accountProfile['subMode'])) {
            $workProfile['subMode'] = $accountProfile['subMode'];
        }
        if (! isset($workProfile['quality']) && isset($accountProfile['quality'])) {
            $workProfile['quality'] = $accountProfile['quality'];
        }

        return $workProfile;
    }

    /**
     * @param  list<string>  $deliveredLangs
     * @param  list<string>  $authorizedAddonIds
     */
    public static function recordAddonDelivery(
        int $userId,
        string $addonId,
        array $deliveredLangs,
        ?int $startupMs,
        ?string $workId,
        array $authorizedAddonIds
    ): void {
        $cleanAddonId = self::sanitizeAddonId($addonId, $authorizedAddonIds);
        if ($cleanAddonId === null) {
            return;
        }
        $cleanLangs = [];
        foreach ($deliveredLangs as $lang) {
            if (self::isCleanLanguageCode($lang)) {
                $l = strtolower(trim((string) $lang));
                if (! in_array($l, $cleanLangs, true)) {
                    $cleanLangs[] = $l;
                }
            }
        }

        $user = DB::table('users')->where('id', $userId)->first(['id', 'playback_profile']);
        if (! $user) {
            return;
        }
        $profile = self::forUser($user, $authorizedAddonIds);
        $tier0 = $profile['tier0Addons'] ?? [];
        $byId = [];
        foreach ($tier0 as $entry) {
            if (isset($entry['addonId'])) {
                $byId[$entry['addonId']] = $entry;
            }
        }

        $speedScore = 85;
        if ($startupMs !== null && $startupMs > 0) {
            if ($startupMs <= 5000) {
                $speedScore = 98;
            } elseif ($startupMs <= 10000) {
                $speedScore = 90;
            } elseif ($startupMs <= 20000) {
                $speedScore = 75;
            } else {
                $speedScore = 60;
            }
        }

        $prev = $byId[$cleanAddonId] ?? ['addonId' => $cleanAddonId, 'langs' => [], 'score' => $speedScore, 'samples' => 0];
        $samples = min(10000, (int) $prev['samples'] + 1);
        $prevScore = (int) $prev['score'];
        $nextScore = $samples === 1 ? $speedScore : (int) round(($prevScore * 3 + $speedScore) / 4);
        $mergedLangs = array_values(array_unique(array_merge($prev['langs'], $cleanLangs)));

        $byId[$cleanAddonId] = [
            'addonId' => $cleanAddonId,
            'langs' => array_slice($mergedLangs, 0, 8),
            'score' => max(0, min(100, $nextScore)),
            'samples' => $samples,
        ];

        $profile['tier0Addons'] = array_values($byId);
        $sanitized = self::sanitizeAccountProfile($profile, $authorizedAddonIds);

        DB::table('users')
            ->where('id', $userId)
            ->update([
                'playback_profile' => json_encode($sanitized),
                'updated_at' => now(),
            ]);

        if ($workId !== null && $workId !== '') {
            $pref = DB::table('user_entity_preferences')
                ->where('user_id', $userId)
                ->where('target_type', 'work')
                ->where(function ($q) use ($workId): void {
                    $q->where('target_id', $workId)->orWhere('entity_id', $workId);
                })
                ->first(['id', 'metadata']);
            if ($pref) {
                $meta = ! empty($pref->metadata) ? (json_decode((string) $pref->metadata, true) ?: []) : [];
                $wp = is_array($meta['playback_profile'] ?? null) ? $meta['playback_profile'] : [];
                $existingAddons = is_array($wp['preferredAddonIds'] ?? null) ? $wp['preferredAddonIds'] : [];
                array_unshift($existingAddons, $cleanAddonId);
                $wp['preferredAddonIds'] = array_values(array_unique($existingAddons));
                $meta['playback_profile'] = self::sanitizeWorkProfile($wp, $authorizedAddonIds);
                DB::table('user_entity_preferences')
                    ->where('id', $pref->id)
                    ->update(['metadata' => json_encode($meta), 'updated_at' => now()]);
            }
        }

        ServiceSessionSnapshot::forget($userId);
    }
}
