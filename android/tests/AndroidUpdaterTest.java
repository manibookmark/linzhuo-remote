package net.linzhuo.android;

import java.nio.charset.StandardCharsets;
import java.util.Base64;

/** Unit tests for RFC 8032 Ed25519 verification and AndroidUpdater manifest/release parsing. */
public final class AndroidUpdaterTest {
    private static void require(boolean ok, String msg) {
        if (!ok) throw new AssertionError(msg);
    }

    private static byte[] hex(String s) {
        byte[] out = new byte[s.length() / 2];
        for (int i = 0; i < out.length; i++) {
            out[i] = (byte) Integer.parseInt(s.substring(2 * i, 2 * i + 2), 16);
        }
        return out;
    }

    private static void testRfc8032Vectors() {
        // RFC 8032 §7.1 Test Vector 1 (empty message)
        byte[] pk1 = hex("d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a");
        byte[] msg1 = new byte[0];
        byte[] sig1 = hex(
                "e5564300c360ac729086e2cc806e828a84877f1eb8e5d974d873e06522490155" +
                "5fb8821590a33bacc61e39701cf9b46bd25bf5f0595bbe24655141438e7a100b");
        require(Ed25519Verify.verify(pk1, msg1, sig1), "RFC 8032 vector 1 failed");

        // RFC 8032 §7.1 Test Vector 2 (1-byte message 0x72)
        byte[] pk2 = hex("3d4017c3e843895a92b70aa74d1b7ebc9c982ccf2ec4968cc0cd55f12af4660c");
        byte[] msg2 = new byte[]{0x72};
        byte[] sig2 = hex(
                "92a009a9f0d4cab8720e820b5f642540a2b27b5416503f8fb3762223ebdb69da" +
                "085ac1e43e15996e458f3613d0f11d8c387b2eaeb4302aeeb00d291612bb0c00");
        require(Ed25519Verify.verify(pk2, msg2, sig2), "RFC 8032 vector 2 failed");

        // RFC 8032 §7.1 Test Vector 3 (2-byte message 0xaf 0x82)
        byte[] pk3 = hex("fc51cd8e6218a1a38da47ed00230f0580816ed13ba3303ac5deb911548908025");
        byte[] msg3 = new byte[]{(byte) 0xaf, (byte) 0x82};
        byte[] sig3 = hex(
                "6291d657deec24024827e69c3abe01a30ce548a284743a445e3680d7db5ac3ac" +
                "18ff9b538d16f290ae67f760984dc6594a7c15e9716ed28dc027beceea1ec40a");
        require(Ed25519Verify.verify(pk3, msg3, sig3), "RFC 8032 vector 3 failed");

        // Tampered message & tampered signature must fail
        require(!Ed25519Verify.verify(pk2, new byte[]{0x73}, sig2), "tampered message accepted");
        byte[] badSig = sig2.clone();
        badSig[0] ^= 1;
        require(!Ed25519Verify.verify(pk2, msg2, badSig), "tampered signature accepted");

        // Non-canonical S >= L must fail
        byte[] malleable = sig1.clone();
        malleable[63] = (byte) 0xff;
        require(!Ed25519Verify.verify(pk1, msg1, malleable), "non-canonical S accepted");
    }

    private static void testManifestAndGitHubParsing() throws Exception {
        // Test raw JSON field extraction preserves exact byte layout including escaped quotes & nested objects.
        String env = "{\"extra\":1,\"manifest\":{\"version\":\"0.4.2\",\"url\":\"https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-android-0.4.2.apk\",\"sha256\":\""
                + "a".repeat(64) + "\",\"size\":56000000,\"notes\":\"Line1\\n\\\"quoted\\\" {ok}\"},\"signature\":\"AAAA\"}";
        String rawManifest = AndroidUpdater.extractRawJsonObjectField(env, "manifest");
        require(rawManifest != null && rawManifest.startsWith("{\"version\":\"0.4.2\"")
                && rawManifest.endsWith("\"notes\":\"Line1\\n\\\"quoted\\\" {ok}\"}"), "raw manifest extraction failed");

        // Invalid signature must fail parseSignedManifest
        boolean rejected = false;
        try {
            AndroidUpdater.parseSignedManifest(env.getBytes(StandardCharsets.UTF_8), Ed25519Verify.OFFICIAL_PUBLIC_KEY_B64);
        } catch (SecurityException expected) {
            rejected = true;
        }
        require(rejected, "invalid Ed25519 manifest signature was accepted");

        // URL allowlist checks
        require(AndroidUpdater.isAllowedManifestApkUrl("https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-android-0.4.2.apk"), "mirror APK allowed");
        require(AndroidUpdater.isAllowedManifestApkUrl("https://github.com/manibookmark/linzhuo-remote/releases/download/android-v0.4.2/Linzhuo-android-0.4.2.apk"), "github APK allowed");
        require(!AndroidUpdater.isAllowedManifestApkUrl("http://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-android-0.4.2.apk"), "HTTP rejected");
        require(!AndroidUpdater.isAllowedManifestApkUrl("https://evil.example/Linzhuo-android-0.4.2.apk"), "foreign host rejected");
        require(!AndroidUpdater.isAllowedManifestApkUrl("https://yl.zj-ai.cn/linzhuo/downloads/Linzhuo-android-0.4.2.exe"), "non-apk rejected");
        require(AndroidUpdater.isAllowedDownloadUrl("https://release-assets.githubusercontent.com/github-production-release-asset/123?sig=1"), "github CDN redirect allowed");
        require(!AndroidUpdater.isAllowedDownloadUrl("https://evil.example/foo.apk"), "foreign redirect rejected");

        // Version comparisons
        require(AndroidUpdater.isNewerVersion("0.4.2", "0.4.1"), "patch bump");
        require(AndroidUpdater.isNewerVersion("0.5.0", "0.4.9"), "minor bump");
        require(AndroidUpdater.isNewerVersion("1.0.0", "0.9.9"), "major bump");
        require(!AndroidUpdater.isNewerVersion("0.4.1", "0.4.1"), "same version");
        require(!AndroidUpdater.isNewerVersion("0.4.0", "0.4.1"), "downgrade");

        // GitHub releases JSON parsing picks highest stable android-vX.Y.Z, ignores desktop v2.0.0 & drafts
        String ghJson = "["
                + "{\"tag_name\":\"v2.0.0\",\"draft\":false,\"prerelease\":false,\"assets\":[]},"
                + "{\"tag_name\":\"android-v0.4.3\",\"draft\":true,\"prerelease\":false,\"assets\":[{\"name\":\"Linzhuo-android-0.4.3.apk\",\"size\":50000000,\"browser_download_url\":\"https://github.com/manibookmark/linzhuo-remote/releases/download/android-v0.4.3/Linzhuo-android-0.4.3.apk\"}]},"
                + "{\"tag_name\":\"android-v0.4.2\",\"draft\":false,\"prerelease\":false,\"html_url\":\"https://github.com/manibookmark/linzhuo-remote/releases/tag/android-v0.4.2\",\"body\":\"更新内容：自动更新与缩放优化\",\"assets\":[{\"name\":\"Linzhuo-android-0.4.2.apk\",\"size\":57000000,\"digest\":\"sha256:" + "b".repeat(64) + "\",\"browser_download_url\":\"https://github.com/manibookmark/linzhuo-remote/releases/download/android-v0.4.2/Linzhuo-android-0.4.2.apk\"}]},"
                + "{\"tag_name\":\"android-v0.4.0\",\"draft\":false,\"prerelease\":false,\"assets\":[]}"
                + "]";
        AndroidUpdater.Release rel = AndroidUpdater.parseGitHubReleases(ghJson, "0.4.1");
        require(rel != null && rel.version.equals("0.4.2") && rel.sha256.equals("b".repeat(64))
                && rel.size == 57000000 && rel.source.equals("github")
                && rel.notes.contains("自动更新"), "GitHub release selection failed");
        require(AndroidUpdater.parseGitHubReleases(ghJson, "0.4.2") == null, "already latest should return null");

        require(AndroidUpdater.parseSha256File("c".repeat(64) + "  Linzhuo-android-0.4.2.apk\n").equals("c".repeat(64)),
                "sha256 file parsing failed");

        // Optional live signature check when passed a real signed envelope on argv[0]
        // (verified separately in test runner).
        require(Base64.getDecoder().decode(Ed25519Verify.OFFICIAL_PUBLIC_KEY_B64).length == 32, "official key length");
    }

    public static void main(String[] args) throws Exception {
        testRfc8032Vectors();
        testManifestAndGitHubParsing();
        if (args.length >= 1) {
            byte[] live = java.nio.file.Files.readAllBytes(java.nio.file.Path.of(args[0]));
            String raw = new String(live, StandardCharsets.UTF_8);
            org.json.JSONObject env = new org.json.JSONObject(raw);
            String manifest = AndroidUpdater.extractRawJsonObjectField(raw, "manifest");
            require(manifest != null && Ed25519Verify.verifyBase64(
                    Ed25519Verify.OFFICIAL_PUBLIC_KEY_B64,
                    manifest.getBytes(StandardCharsets.UTF_8),
                    env.getString("signature")), "live official signed manifest verification failed");
            System.out.println("Verified live official Ed25519 signature cleanly.");
        }
        if (args.length >= 2 && "live-github".equals(args[1])) {
            AndroidUpdater.Release ghRel = AndroidUpdater.fetchLatestRelease(
                    "0.3.0",
                    new String[]{AndroidUpdater.MIRROR_MANIFEST_URL, AndroidUpdater.PAGES_MANIFEST_URL},
                    AndroidUpdater.GITHUB_RELEASES_URL,
                    Ed25519Verify.OFFICIAL_PUBLIC_KEY_B64);
            require(ghRel != null && AndroidUpdater.isNewerVersion(ghRel.version, "0.3.0")
                    && !ghRel.sha256.isEmpty() && ghRel.size > 10_000_000,
                    "live GitHub Releases fallback failed to discover newer Android APK");
            System.out.println("Live GitHub Releases fallback verified: v" + ghRel.version + " (" + ghRel.size + " bytes, sha256=" + ghRel.sha256.substring(0, 12) + "...)");
        }
        System.out.println("Ed25519 verifier and AndroidUpdater tests passed.");
    }
}
