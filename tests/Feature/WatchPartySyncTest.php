<?php

namespace Tests\Feature;

use App\Events\WatchPartyMessageSent;
use App\Events\WatchPartyUpdated;
use App\Models\User;
use Illuminate\Foundation\Testing\RefreshDatabase;
use Illuminate\Support\Facades\Event;
use Tests\TestCase;

class WatchPartySyncTest extends TestCase
{
    use RefreshDatabase;

    public function test_leader_play_pause_seek_and_persistent_moderation_sync_via_websocket(): void
    {
        Event::fake([WatchPartyUpdated::class, WatchPartyMessageSent::class]);

        $leader = User::factory()->create(['tier' => 2, 'handle' => 'leader1']);
        $member = User::factory()->create(['tier' => 2, 'handle' => 'member1']);

        // 1. Leader creates private party room
        $createRes = $this->actingAs($leader)->postJson('/api/watch-party/rooms', [
            'mode' => 'party',
        ]);
        $createRes->assertStatus(201);
        $code = (string) $createRes->json('room.code');
        $this->assertNotEmpty($code);

        // 2. Member joins room
        $this->actingAs($member)->postJson("/api/watch-party/rooms/{$code}/join")
            ->assertOk()
            ->assertJsonPath('status', 'joined');

        // 3. Leader force-starts (paused, no autoplay)
        $this->actingAs($leader)->postJson("/api/watch-party/rooms/{$code}/force-start", ['play' => false])
            ->assertOk()
            ->assertJsonPath('room.phase', 'playing')
            ->assertJsonPath('room.status', 'paused');

        // 4. Leader plays at 42.5s -> broadcasts WatchPartyUpdated
        $this->actingAs($leader)->postJson("/api/watch-party/rooms/{$code}/control", [
            'action' => 'play',
            'positionSeconds' => 42.5,
        ])->assertOk()
            ->assertJsonPath('room.status', 'playing');

        Event::assertDispatched(WatchPartyUpdated::class, function (WatchPartyUpdated $e) use ($code) {
            return strtoupper($e->code) === strtoupper($code)
                && ($e->room['status'] ?? null) === 'playing'
                && $e->broadcastAs() === 'room.updated';
        });

        // 5. Leader pauses at 45.25s -> broadcasts WatchPartyUpdated paused
        $this->actingAs($leader)->postJson("/api/watch-party/rooms/{$code}/control", [
            'action' => 'pause',
            'positionSeconds' => 45.25,
        ])->assertOk()
            ->assertJsonPath('room.status', 'paused');

        // 6. Chat message broadcasts on presence channel as room.message
        $this->actingAs($leader)->postJson("/api/watch-party/rooms/{$code}/messages", [
            'body' => 'sincronizado!',
        ])->assertCreated();

        Event::assertDispatched(WatchPartyMessageSent::class, function (WatchPartyMessageSent $e) use ($code) {
            return strtoupper($e->code) === strtoupper($code)
                && $e->broadcastAs() === 'room.message';
        });

        // 7. Leader promotes member to moderator, then bans -> persists in a brand new room
        $this->actingAs($leader)->postJson("/api/watch-party/rooms/{$code}/moderate", [
            'targetUserId' => $member->id,
            'action' => 'promote_mod',
        ])->assertOk();

        $this->actingAs($leader)->postJson("/api/watch-party/rooms/{$code}/moderate", [
            'targetUserId' => $member->id,
            'action' => 'ban',
        ])->assertOk();

        $room2Code = (string) $this->actingAs($leader)->postJson('/api/watch-party/rooms', [
            'mode' => 'party',
        ])->assertStatus(201)->json('room.code');

        $this->actingAs($member)->postJson("/api/watch-party/rooms/{$room2Code}/join")
            ->assertStatus(403)
            ->assertJsonPath('error', 'banned_from_room');
    }

    public function test_leader_long_seek_triggers_short_stabilizing_hold_for_active_members(): void
    {
        Event::fake([WatchPartyUpdated::class]);

        $leader = User::factory()->create(['tier' => 2, 'handle' => 'leader_seek']);
        $member = User::factory()->create(['tier' => 2, 'handle' => 'member_seek']);

        $code = (string) $this->actingAs($leader)->postJson('/api/watch-party/rooms', [
            'mode' => 'party',
        ])->assertStatus(201)->json('room.code');

        $this->actingAs($member)->postJson("/api/watch-party/rooms/{$code}/join")->assertOk();
        $this->actingAs($leader)->postJson("/api/watch-party/rooms/{$code}/force-start", ['play' => true])->assertOk();

        // Jump +90s (OP skip) with 2 active members -> triggers short stabilizing hold
        $seekRes = $this->actingAs($leader)->postJson("/api/watch-party/rooms/{$code}/control", [
            'action' => 'seek',
            'positionSeconds' => 95.0,
        ]);
        $seekRes->assertOk()
            ->assertJsonPath('room.phase', 'stabilizing');
        $this->assertGreaterThanOrEqual(95.0, (float) $seekRes->json('room.effectivePositionSeconds'));
    }
}
