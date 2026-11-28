<?php

use App\Models\User;
use Illuminate\Support\Facades\Broadcast;

Broadcast::channel('App.Models.User.{id}', function (User $user, int $id): bool {
    return (int) $user->id === $id;
});

Broadcast::channel('watch-party.{code}', function (User $user): array|bool {
    if (! $user->hasActiveAniriumPlus()) {
        return false;
    }

    return [
        'id' => (int) $user->id,
        'name' => (string) $user->name,
        'handle' => $user->handle,
    ];
});
