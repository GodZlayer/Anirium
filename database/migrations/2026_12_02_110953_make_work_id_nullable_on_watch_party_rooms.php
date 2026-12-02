<?php

use Illuminate\Database\Migrations\Migration;
use Illuminate\Database\Schema\Blueprint;
use Illuminate\Support\Facades\Schema;

return new class extends Migration
{
    public function up(): void
    {
        Schema::table('watch_party_rooms', function (Blueprint $table) {
            $table->uuid('work_id')->nullable()->change();
        });
    }

    public function down(): void
    {
        Schema::table('watch_party_rooms', function (Blueprint $table) {
            $table->uuid('work_id')->nullable(false)->change();
        });
    }
};
