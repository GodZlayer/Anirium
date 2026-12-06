<?php

use Illuminate\Database\Migrations\Migration;
use Illuminate\Database\Schema\Blueprint;
use Illuminate\Support\Facades\Schema;

return new class extends Migration
{
    public function up(): void
    {
        Schema::table('watch_party_members', function (Blueprint $table) {
            if (! Schema::hasColumn('watch_party_members', 'muted_until')) {
                $table->timestamp('muted_until')->nullable()->after('is_ready');
            }
            if (! Schema::hasColumn('watch_party_members', 'banned_at')) {
                $table->timestamp('banned_at')->nullable()->after('muted_until');
            }
        });
    }

    public function down(): void
    {
        Schema::table('watch_party_members', function (Blueprint $table) {
            if (Schema::hasColumn('watch_party_members', 'banned_at')) {
                $table->dropColumn('banned_at');
            }
            if (Schema::hasColumn('watch_party_members', 'muted_until')) {
                $table->dropColumn('muted_until');
            }
        });
    }
};
