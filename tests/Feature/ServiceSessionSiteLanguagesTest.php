<?php

namespace Tests\Feature;

use App\Support\SiteLanguages;
use Tests\TestCase;

class ServiceSessionSiteLanguagesTest extends TestCase
{
    public function test_site_languages_extracts_all_declared_locales_from_design_strings(): void
    {
        $languages = SiteLanguages::all();
        $codes = array_column($languages, 'code');

        $this->assertContains('pt-BR', $codes);
        $this->assertContains('en-US', $codes);
        $this->assertContains('ja-JP', $codes);
        $this->assertContains('es-ES', $codes);
        $this->assertContains('fr-FR', $codes);
        $this->assertContains('de-DE', $codes);

        foreach ($languages as $entry) {
            $this->assertNotEmpty($entry['label']);
            $this->assertNotEmpty($entry['nativeName']);
            $this->assertNotEmpty($entry['translatedTitle']);
        }
    }

    public function test_site_languages_automatically_picks_up_newly_added_locales_without_hardcoding(): void
    {
        $tempPath = tempnam(sys_get_temp_dir(), 'anirium_lang_');
        $this->assertIsString($tempPath);

        try {
            file_put_contents($tempPath, <<<'TS'
export const I18N_DICTIONARY = {
  "pt-BR": { labels: {} },
  "it-IT": { labels: {} },
  "ko-KR": { labels: {} },
  "ro-RO": { labels: {} },
};
TS);

            $languages = SiteLanguages::all($tempPath);
            $codes = array_column($languages, 'code');

            $this->assertSame(['pt-BR', 'it-IT', 'ko-KR', 'ro-RO'], $codes);
        } finally {
            @unlink($tempPath);
        }
    }
}
