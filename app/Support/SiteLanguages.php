<?php

namespace App\Support;

use Illuminate\Support\Facades\Cache;
use Locale;

class SiteLanguages
{
    /**
     * @var array<string, array{native: string, translatedSuffix: string}>
     */
    private const KNOWN_LABELS = [
        'pt-BR' => ['native' => 'Português', 'translatedSuffix' => 'Traduzida'],
        'en-US' => ['native' => 'English', 'translatedSuffix' => 'Translated'],
        'ja-JP' => ['native' => '日本語', 'translatedSuffix' => '翻訳'],
        'es-ES' => ['native' => 'Español', 'translatedSuffix' => 'Traducida'],
        'fr-FR' => ['native' => 'Français', 'translatedSuffix' => 'Traduite'],
        'de-DE' => ['native' => 'Deutsch', 'translatedSuffix' => 'Übersetzt'],
    ];

    /**
     * Dynamically extract all site languages declared in I18N_DICTIONARY
     * inside resources/js/lib/designStrings.ts (zero hardcoded language list).
     *
     * @return array<int, array{code: string, label: string, nativeName: string, translatedTitle: string}>
     */
    public static function all(?string $designStringsPath = null): array
    {
        $path = $designStringsPath ?? resource_path('js/lib/designStrings.ts');
        if (! is_file($path) || ! is_readable($path)) {
            return self::formatCodes(array_keys(self::KNOWN_LABELS));
        }

        $mtime = (int) (@filemtime($path) ?: 0);
        $cacheKey = 'anirium:site_languages:'.md5($path.':'.$mtime);

        return Cache::remember($cacheKey, 3600, function () use ($path): array {
            $codes = self::extractCodesFromDesignStrings($path);
            if ($codes === []) {
                $codes = array_keys(self::KNOWN_LABELS);
            }

            return self::formatCodes($codes);
        });
    }

    /**
     * @return array<int, string>
     */
    public static function extractCodesFromDesignStrings(string $path): array
    {
        $content = @file_get_contents($path);
        if (! is_string($content) || $content === '') {
            return [];
        }

        $dictPos = strpos($content, 'I18N_DICTIONARY');
        if ($dictPos === false) {
            return [];
        }

        $slice = substr($content, $dictPos);
        $codes = [];
        $seen = [];

        if (preg_match_all('/^\s{0,4}["\']([a-z]{2,3}(?:-[A-Za-z0-9]{2,8})*)["\']\s*:\s*\{/m', $slice, $matches)) {
            foreach ($matches[1] as $code) {
                $trimmed = trim($code);
                $lower = strtolower($trimmed);
                if ($trimmed === '' || isset($seen[$lower])) {
                    continue;
                }
                $seen[$lower] = true;
                $codes[] = $trimmed;
                if (count($codes) >= 64) {
                    break;
                }
            }
        }

        return $codes;
    }

    /**
     * @param  array<int, string>  $codes
     * @return array<int, array{code: string, label: string, nativeName: string, translatedTitle: string}>
     */
    private static function formatCodes(array $codes): array
    {
        $result = [];
        foreach ($codes as $code) {
            $native = self::KNOWN_LABELS[$code]['native'] ?? self::displayLanguageName($code);
            $suffix = self::KNOWN_LABELS[$code]['translatedSuffix'] ?? 'Auto';
            $result[] = [
                'code' => $code,
                'label' => strtoupper($code),
                'nativeName' => $native,
                'translatedTitle' => "{$native} ({$suffix})",
            ];
        }

        return $result;
    }

    private static function displayLanguageName(string $code): string
    {
        if (class_exists(Locale::class)) {
            $name = Locale::getDisplayLanguage($code, $code);
            if (is_string($name) && trim($name) !== '' && strcasecmp($name, $code) !== 0) {
                return mb_convert_case(trim($name), MB_CASE_TITLE, 'UTF-8');
            }
        }

        return strtoupper($code);
    }
}
