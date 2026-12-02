<?php

namespace App\Events;

use Illuminate\Broadcasting\InteractsWithSockets;
use Illuminate\Broadcasting\PresenceChannel;
use Illuminate\Broadcasting\PrivateChannel;
use Illuminate\Contracts\Broadcasting\ShouldBroadcastNow;
use Illuminate\Foundation\Events\Dispatchable;
use Illuminate\Queue\SerializesModels;

class WatchPartyUpdated implements ShouldBroadcastNow
{
    use Dispatchable, InteractsWithSockets, SerializesModels;

    /**
     * @param  array<string, mixed>  $room
     */
    public function __construct(
        public string $code,
        public array $room,
    ) {
        // Ensure broadcast payload is viewer-agnostic; clients derive isLeader/isModerator locally.
        unset($this->room['isLeader'], $this->room['isModerator']);
    }

    public function broadcastOn(): array
    {
        $code = strtoupper($this->code);

        return [
            new PresenceChannel('watch-party.'.$code),
            new PrivateChannel('watch-party.'.$code),
        ];
    }

    public function broadcastAs(): string
    {
        return 'room.updated';
    }
}
