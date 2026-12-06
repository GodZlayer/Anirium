<?php

use Illuminate\Database\Migrations\Migration;
use Illuminate\Database\Schema\Blueprint;
use Illuminate\Support\Facades\Schema;

return new class extends Migration
{
    public function up(): void
    {
        if (! Schema::hasTable('watch_party_leader_rules')) {
            Schema::create('watch_party_leader_rules', function (Blueprint $table) {
                $table->id();
                $table->foreignId('leader_user_id')->constrained('users')->cascadeOnDelete();
                $table->foreignId('target_user_id')->constrained('users')->cascadeOnDelete();
                $table->boolean('is_moderator')->default(false);
                $table->timestamp('muted_until')->nullable();
                $table->timestamp('banned_at')->nullable();
                $table->timestamps();

                $table->unique(['leader_user_id', 'target_user_id']);
            });
        }
    }

    public function down(): void
    {
        Schema::dropIfExists('watch_party_leader_rules');
    }
};
