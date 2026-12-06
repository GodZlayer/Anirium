<?php

namespace Tests\Feature;

use App\Models\User;
use App\Support\PlaybackPreferenceProfile;
use Illuminate\Foundation\Testing\RefreshDatabase;
use Illuminate\Support\Facades\DB;
use Tests\TestCase;

class PlaybackPreferenceProfileTest extends TestCase
{
    use RefreshDatabase;

    public function test_account_and_work_playback_profile_persists_cleanly_and_rejects_piracy_payloads(): void
    {
        $user = User::factory()->create(['tier' => 2]);
        $validAddonId = 'remote-'.str_repeat('a', 32);

        DB::table('user_addons')->insert([
            'user_id' => $user->id,
            'addon_id' => $validAddonId,
            'name' => 'Test Addon',
            'version' => '1.0.0',
            'type' => 'community',
            'enabled' => true,
            'created_at' => now(),
            'updated_at' => now(),
        ]);

        $workId = '11111111-2222-3333-4444-555555555555';

        $response = $this->actingAs($user)->postJson('/api/account/playback-profile', [
            'workId' => $workId,
            'audioLang' => 'por',
            'fallbackAudioLang' => 'jpn',
            'subLang' => 'por',
            'subMode' => 'complementary',
            'quality' => '1080p',
            'preferredAddonIds' => [
                $validAddonId,
                'magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',
                'https://evil.example/manifest.json',
                str_repeat('b', 40),
                'unauthorized-addon',
            ],
        ]);

        $response->assertOk()
            ->assertJsonPath('status', 'saved')
            ->assertJsonPath('accountPlaybackProfile.primaryAudioLang', 'por')
            ->assertJsonPath('accountPlaybackProfile.secondaryAudioLang', 'jpn')
            ->assertJsonPath('accountPlaybackProfile.primarySubLang', 'por')
            ->assertJsonPath('accountPlaybackProfile.subMode', 'complementary')
            ->assertJsonPath('accountPlaybackProfile.quality', '1080p')
            ->assertJsonPath('workPlaybackProfile.preferredAddonIds', [$validAddonId]);

        $freshUser = DB::table('users')->where('id', $user->id)->first();
        $this->assertNotNull($freshUser);
        $this->assertStringNotContainsString('magnet:', (string) $freshUser->playback_profile);
        $this->assertStringNotContainsString('evil.example', (string) $freshUser->playback_profile);

        // Brand-new unseen work inherits global account habits
        $unseenWork = PlaybackPreferenceProfile::forWork($freshUser, '99999999-8888-7777-6666-555555555555', [$validAddonId]);
        $this->assertSame('por', $unseenWork['audioLang'] ?? null);
        $this->assertSame('jpn', $unseenWork['fallbackAudioLang'] ?? null);
        $this->assertSame('complementary', $unseenWork['subMode'] ?? null);
    }

    public function test_record_addon_delivery_promotes_authorized_addon_to_tier0(): void
    {
        $user = User::factory()->create(['tier' => 2]);
        $validAddonId = 'remote-'.str_repeat('c', 32);

        PlaybackPreferenceProfile::recordAddonDelivery(
            $user->id,
            $validAddonId,
            ['por', 'jpn', 'https://bad.url'],
            4200,
            null,
            [$validAddonId]
        );

        $freshUser = DB::table('users')->where('id', $user->id)->first();
        $profile = PlaybackPreferenceProfile::forUser($freshUser, [$validAddonId]);

        $this->assertNotEmpty($profile['tier0Addons'] ?? []);
        $this->assertSame($validAddonId, $profile['tier0Addons'][0]['addonId']);
        $this->assertSame(['por', 'jpn'], $profile['tier0Addons'][0]['langs']);
        $this->assertSame(98, $profile['tier0Addons'][0]['score']);
    }
}
