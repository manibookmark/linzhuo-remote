package net.linzhuo.android;

import android.app.PendingIntent;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageInfo;
import android.content.pm.PackageInstaller;
import android.content.pm.PackageManager;
import android.content.pm.Signature;
import android.content.pm.SigningInfo;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;
import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.Arrays;
import java.util.HashSet;
import java.util.Locale;
import java.util.Set;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * Self-update manager for Linzhuo Android:
 * 1. Checks Ed25519-signed mirror manifest (https://yl.zj-ai.cn/linzhuo/updates/android.json),
 *    falling back cleanly to official GitHub Releases (android-vX.Y.Z).
 * 2. Streams APK over HTTPS, checks byte size and SHA-256 checksum, and verifies package name,
 *    higher versionCode, and matching signing certificate before handing off to PackageInstaller.
 */
final class AndroidUpdater {
    static final String MIRROR_MANIFEST_URL = "https://yl.zj-ai.cn/linzhuo/updates/android.json";
    static final String PAGES_MANIFEST_URL = "https://manibookmark.github.io/linzhuo-remote/updates/android.json";
    static final String GITHUB_RELEASES_URL = "https://api.github.com/repos/manibookmark/linzhuo-remote/releases?per_page=15";
    static final String OFFICIAL_PAGE_URL = "https://lz.zj-ai.cn/#android";
    static final String OFFICIAL_RELEASE_CERT_SHA256 = "d3bff76beb3cbc7fee71fa9dd725649f353e0370c63e1f3cc667e083a533a4ea";
    static final String ACTION_INSTALL_RESULT = "net.linzhuo.android.UPDATE_INSTALL_RESULT";
    static final int REQUEST_INSTALL_RESULT = 21;

    private static final int MAX_MANIFEST_BYTES = 64 * 1024;
    private static final int MAX_GITHUB_RELEASES_BYTES = 2 * 1024 * 1024;
    private static final int MAX_SHA_BYTES = 512;
    private static final long MAX_APK_BYTES = 128L * 1024L * 1024L;
    private static final int MAX_REDIRECTS = 5;
    private static final Pattern SEMVER = Pattern.compile("^(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)$");
    private static final Pattern ANDROID_TAG = Pattern.compile("^android-v((?:0|[1-9][0-9]*)\\.(?:0|[1-9][0-9]*)\\.(?:0|[1-9][0-9]*))$");
    private static final Pattern SHA256_HEX = Pattern.compile("^[0-9a-fA-F]{64}$");

    interface Listener {
        void onUpdateState(JSONObject state);
    }

    static final class Release {
        final String version;
        final String url;
        final String sha256;
        final long size;
        final String notes;
        final String source;
        final boolean signed;
        final String pageUrl;

        Release(String version, String url, String sha256, long size, String notes, String source, boolean signed, String pageUrl) {
            this.version = version;
            this.url = url;
            this.sha256 = sha256 == null ? "" : sha256.toLowerCase(Locale.ROOT);
            this.size = size;
            this.notes = notes == null ? "" : notes.trim();
            this.source = source;
            this.signed = signed;
            this.pageUrl = pageUrl == null || pageUrl.isEmpty() ? OFFICIAL_PAGE_URL : pageUrl;
        }
    }

    private final Context ctx;
    private final Class<?> callbackActivity;
    private final Handler main = new Handler(Looper.getMainLooper());
    private final ExecutorService worker = Executors.newSingleThreadExecutor();
    private final String currentVersion;
    private final long currentVersionCode;

    private volatile Listener listener;
    private volatile boolean cancelled;
    private volatile HttpURLConnection activeConn;

    private String state = "idle";
    private String message = "";
    private Release available;
    private File verifiedApk;
    private String verifiedVersion = "";
    private long receivedBytes;
    private long totalBytes;

    AndroidUpdater(Context context, Class<?> callbackActivity) {
        this.ctx = context.getApplicationContext();
        this.callbackActivity = callbackActivity;
        String ver = "0.0.0";
        long code = 0;
        try {
            PackageInfo info = ctx.getPackageManager().getPackageInfo(ctx.getPackageName(), 0);
            if (info.versionName != null && !info.versionName.trim().isEmpty()) {
                ver = info.versionName.trim();
            }
            code = info.getLongVersionCode();
        } catch (PackageManager.NameNotFoundException ignored) { }
        this.currentVersion = ver;
        this.currentVersionCode = code;
    }

    String currentVersion() { return currentVersion; }
    long currentVersionCode() { return currentVersionCode; }

    void setListener(Listener listener) {
        this.listener = listener;
        emit();
    }

    synchronized JSONObject snapshot() {
        JSONObject obj = new JSONObject();
        try {
            obj.put("state", state);
            obj.put("currentVersion", currentVersion);
            obj.put("currentVersionCode", currentVersionCode);
            obj.put("message", message);
            obj.put("received", receivedBytes);
            obj.put("total", totalBytes);
            obj.put("percent", totalBytes > 0 ? (int) Math.min(100, (receivedBytes * 100L) / totalBytes) : 0);
            obj.put("canInstall", canRequestInstalls());
            obj.put("hasDownloadedApk", verifiedApk != null && verifiedApk.isFile() && available != null
                    && available.version.equals(verifiedVersion));
            if (available != null) {
                obj.put("version", available.version);
                obj.put("notes", available.notes);
                obj.put("size", available.size);
                obj.put("source", available.source);
                obj.put("signed", available.signed);
                obj.put("pageUrl", available.pageUrl);
            }
        } catch (JSONException ignored) { }
        return obj;
    }

    private boolean canRequestInstalls() {
        try {
            return ctx.getPackageManager().canRequestPackageInstalls();
        } catch (RuntimeException ignored) {
            return false;
        }
    }

    private void emit() {
        Listener target = listener;
        if (target == null) return;
        JSONObject snap = snapshot();
        main.post(() -> {
            Listener active = listener;
            if (active != null) active.onUpdateState(snap);
        });
    }

    void check(boolean manual) {
        synchronized (this) {
            if ("checking".equals(state) || "downloading".equals(state)
                    || "verifying".equals(state) || "installing".equals(state)) {
                emit();
                return;
            }
            if (manual) {
                state = "checking";
                message = "正在检查更新…";
                emit();
            }
        }
        worker.execute(() -> {
            try {
                Release found = fetchLatestRelease(currentVersion,
                        new String[]{MIRROR_MANIFEST_URL, PAGES_MANIFEST_URL},
                        GITHUB_RELEASES_URL, Ed25519Verify.OFFICIAL_PUBLIC_KEY_B64);
                synchronized (this) {
                    if (found != null) {
                        if (available == null || !found.version.equals(available.version)) {
                            verifiedApk = null;
                            verifiedVersion = "";
                        }
                        available = found;
                        receivedBytes = 0;
                        totalBytes = found.size;
                        state = "available";
                        message = "发现新版本 v" + found.version + (found.signed ? "（已通过官方签名校验）" : "");
                    } else {
                        available = null;
                        state = manual ? "upToDate" : "idle";
                        message = manual ? "当前已是最新版本（v" + currentVersion + "）。" : "";
                    }
                }
            } catch (Exception err) {
                synchronized (this) {
                    if (manual) {
                        state = "error";
                        message = "检查更新失败：" + friendlyError(err);
                    } else if ("checking".equals(state)) {
                        state = "idle";
                        message = "";
                    }
                }
            }
            emit();
        });
    }

    void startDownloadAndInstall() {
        final Release target;
        final File existing;
        synchronized (this) {
            if (available == null) {
                check(true);
                return;
            }
            if ("downloading".equals(state) || "verifying".equals(state) || "installing".equals(state)) {
                emit();
                return;
            }
            target = available;
            existing = (verifiedApk != null && verifiedApk.isFile() && target.version.equals(verifiedVersion))
                    ? verifiedApk : null;
            cancelled = false;
        }
        if (existing != null) {
            beginInstall(existing, target);
            return;
        }
        synchronized (this) {
            state = "downloading";
            receivedBytes = 0;
            totalBytes = target.size;
            message = "正在下载邻桌 Android v" + target.version + "…";
        }
        emit();

        worker.execute(() -> {
            File dir = new File(ctx.getCacheDir(), "updates");
            if (!dir.isDirectory() && !dir.mkdirs()) {
                fail("无法创建临时更新目录。");
                return;
            }
            cleanupOldApks(dir);
            File part = new File(dir, "Linzhuo-android-" + target.version + ".apk.part");
            File finalApk = new File(dir, "Linzhuo-android-" + target.version + ".apk");
            try {
                String actualSha = downloadFile(target.url, target.size, part);
                if (cancelled) {
                    deleteQuietly(part);
                    synchronized (this) {
                        state = "available";
                        receivedBytes = 0;
                        message = "已取消下载。";
                    }
                    emit();
                    return;
                }
                synchronized (this) {
                    state = "verifying";
                    message = "正在校验安装包完整性与签名证书…";
                }
                emit();

                if (!target.sha256.isEmpty() && !target.sha256.equalsIgnoreCase(actualSha)) {
                    deleteQuietly(part);
                    fail("安装包 SHA-256 校验不匹配，已中止更新。");
                    return;
                }
                if (finalApk.exists()) deleteQuietly(finalApk);
                if (!part.renameTo(finalApk)) {
                    deleteQuietly(part);
                    fail("无法保存校验后的安装包。");
                    return;
                }
                String certError = verifyDownloadedApk(finalApk);
                if (certError != null) {
                    deleteQuietly(finalApk);
                    fail(certError);
                    return;
                }
                synchronized (this) {
                    verifiedApk = finalApk;
                    verifiedVersion = target.version;
                }
                beginInstall(finalApk, target);
            } catch (Exception err) {
                deleteQuietly(part);
                if (cancelled) {
                    synchronized (this) {
                        state = "available";
                        receivedBytes = 0;
                        message = "已取消下载。";
                    }
                    emit();
                } else {
                    fail("下载更新失败：" + friendlyError(err));
                }
            }
        });
    }

    void cancel() {
        cancelled = true;
        HttpURLConnection conn = activeConn;
        if (conn != null) conn.disconnect();
    }

    void retryInstallIfReady() {
        final File apk;
        final Release target;
        synchronized (this) {
            if (!"needPermission".equals(state) && !"ready".equals(state)) {
                emit();
                return;
            }
            apk = verifiedApk;
            target = available;
        }
        if (apk != null && apk.isFile() && target != null && canRequestInstalls()) {
            beginInstall(apk, target);
        } else {
            emit();
        }
    }

    private void beginInstall(File apk, Release target) {
        if (!canRequestInstalls()) {
            synchronized (this) {
                state = "needPermission";
                message = "安装包已校验完成，请先允许邻桌「安装未知应用」，返回后自动继续升级。";
            }
            emit();
            return;
        }
        synchronized (this) {
            state = "installing";
            message = "正在调起系统安装器升级到 v" + target.version + "…";
        }
        emit();
        worker.execute(() -> {
            PackageInstaller.Session session = null;
            try {
                PackageInstaller installer = ctx.getPackageManager().getPackageInstaller();
                PackageInstaller.SessionParams params = new PackageInstaller.SessionParams(
                        PackageInstaller.SessionParams.MODE_FULL_INSTALL);
                params.setAppPackageName(ctx.getPackageName());
                params.setSize(apk.length());
                int sessionId = installer.createSession(params);
                session = installer.openSession(sessionId);
                try (InputStream in = new FileInputStream(apk);
                     OutputStream out = session.openWrite("linzhuo-update.apk", 0, apk.length())) {
                    byte[] buf = new byte[64 * 1024];
                    int read;
                    while ((read = in.read(buf)) != -1) {
                        out.write(buf, 0, read);
                    }
                    session.fsync(out);
                }
                Intent callback = new Intent(ctx, callbackActivity).setAction(ACTION_INSTALL_RESULT);
                int flags = PendingIntent.FLAG_UPDATE_CURRENT
                        | (Build.VERSION.SDK_INT >= 31 ? PendingIntent.FLAG_MUTABLE : 0);
                PendingIntent pending = PendingIntent.getActivity(ctx, REQUEST_INSTALL_RESULT, callback, flags);
                session.commit(pending.getIntentSender());
                session.close();
                session = null;
            } catch (Exception err) {
                if (session != null) {
                    try { session.abandon(); } catch (RuntimeException ignored) { }
                    try { session.close(); } catch (RuntimeException ignored) { }
                }
                synchronized (this) {
                    state = "ready";
                    message = "无法拉起系统安装器：" + friendlyError(err);
                }
                emit();
            }
        });
    }

    /** Handles the PackageInstaller commit callback delivered to MainActivity.onNewIntent. */
    Intent handleInstallIntent(Intent intent) {
        if (intent == null || !ACTION_INSTALL_RESULT.equals(intent.getAction())) return null;
        int status = intent.getIntExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE);
        if (status == PackageInstaller.STATUS_PENDING_USER_ACTION) {
            Intent confirm = intent.getParcelableExtra(Intent.EXTRA_INTENT);
            if (confirm != null) {
                synchronized (this) {
                    state = "installing";
                    message = "请在系统弹窗中点击「更新」完成安装。";
                }
                emit();
                return confirm;
            }
        }
        if (status == PackageInstaller.STATUS_SUCCESS) {
            synchronized (this) {
                state = "upToDate";
                message = "更新安装完成。";
                if (verifiedApk != null) deleteQuietly(verifiedApk);
                verifiedApk = null;
                verifiedVersion = "";
            }
            emit();
            return null;
        }
        String msg;
        if (status == PackageInstaller.STATUS_FAILURE_ABORTED) {
            msg = "已取消安装，点「立即安装」可随时继续升级。";
        } else if (status == PackageInstaller.STATUS_FAILURE_CONFLICT) {
            msg = "安装包签名或版本冲突，请先卸载旧版测试包后再从官网安装正式版。";
        } else if (status == PackageInstaller.STATUS_FAILURE_STORAGE) {
            msg = "手机存储空间不足，清理空间后请重试安装。";
        } else if (status == PackageInstaller.STATUS_FAILURE_BLOCKED) {
            msg = "系统安全策略拦截了本次安装，请检查应用信息中的「安装未知应用」或纯净模式设置。";
        } else {
            String detail = intent.getStringExtra(PackageInstaller.EXTRA_STATUS_MESSAGE);
            msg = "安装未完成" + (detail != null && !detail.isEmpty() ? "（" + detail + "）" : "，请重试。");
        }
        synchronized (this) {
            state = (verifiedApk != null && verifiedApk.isFile()) ? "ready" : "error";
            message = msg;
        }
        emit();
        return null;
    }

    void onInstallLaunchFailed(Throwable err) {
        synchronized (this) {
            state = (verifiedApk != null && verifiedApk.isFile()) ? "ready" : "error";
            message = "无法打开系统安装确认界面：" + friendlyError(err);
        }
        emit();
    }

    private void fail(String reason) {
        synchronized (this) {
            state = available != null ? "available" : "error";
            message = reason;
        }
        emit();
    }

    private String verifyDownloadedApk(File apk) {
        try {
            PackageManager pm = ctx.getPackageManager();
            PackageInfo archive = pm.getPackageArchiveInfo(apk.getAbsolutePath(),
                    PackageManager.GET_SIGNING_CERTIFICATES);
            if (archive == null) return "安装包解析失败，文件可能已损坏。";
            if (!ctx.getPackageName().equals(archive.packageName)) {
                return "安装包应用标识不匹配，已拒绝安装。";
            }
            if (archive.getLongVersionCode() <= currentVersionCode) {
                return "下载的安装包版本不高于当前版本，无需覆盖安装。";
            }
            Set<String> installedCerts = certFingerprints(pm.getPackageInfo(
                    ctx.getPackageName(), PackageManager.GET_SIGNING_CERTIFICATES));
            Set<String> candidateCerts = certFingerprints(archive);
            if (installedCerts.isEmpty() || candidateCerts.isEmpty()) {
                return "无法读取安装包签名证书，已中止更新。";
            }
            if (!installedCerts.equals(candidateCerts)) {
                return "安装包签名证书与当前应用不一致，已拒绝安装。";
            }
            if (installedCerts.contains(OFFICIAL_RELEASE_CERT_SHA256)
                    && !candidateCerts.contains(OFFICIAL_RELEASE_CERT_SHA256)) {
                return "安装包未通过官方发布证书校验，已拒绝安装。";
            }
            return null;
        } catch (Exception err) {
            return "安装包签名校验失败：" + friendlyError(err);
        }
    }

    private static Set<String> certFingerprints(PackageInfo info) throws NoSuchAlgorithmException {
        Set<String> out = new HashSet<>();
        if (info == null) return out;
        SigningInfo signing = info.signingInfo;
        Signature[] signers = signing == null ? null
                : (signing.hasMultipleSigners() ? signing.getApkContentsSigners() : signing.getSigningCertificateHistory());
        if (signers == null) {
            // Fallback for OEM PackageManager builds that omit signingInfo on archive inspection.
            @SuppressWarnings("deprecation")
            Signature[] legacy = info.signatures;
            signers = legacy;
        }
        if (signers == null) return out;
        MessageDigest sha = MessageDigest.getInstance("SHA-256");
        for (Signature sig : signers) {
            if (sig == null) continue;
            out.add(toHex(sha.digest(sig.toByteArray())));
            sha.reset();
        }
        return out;
    }

    private String downloadFile(String url, long expectedSize, File dest) throws Exception {
        HttpURLConnection conn = openDownload(url);
        activeConn = conn;
        try {
            int code = conn.getResponseCode();
            if (code != 200) throw new IOException("更新服务器返回 HTTP " + code);
            long contentLength = conn.getContentLengthLong();
            long total = expectedSize > 0 ? expectedSize : (contentLength > 0 ? contentLength : 0);
            if (total > MAX_APK_BYTES) throw new IOException("安装包体积超过安全上限");
            synchronized (this) { totalBytes = total; }

            MessageDigest sha = MessageDigest.getInstance("SHA-256");
            long received = 0;
            long lastEmit = 0;
            byte[] buf = new byte[32 * 1024];
            try (InputStream in = conn.getInputStream();
                 OutputStream out = new FileOutputStream(dest)) {
                int read;
                while ((read = in.read(buf)) != -1) {
                    if (cancelled) return "";
                    received += read;
                    if (received > MAX_APK_BYTES) throw new IOException("安装包体积超过安全上限");
                    out.write(buf, 0, read);
                    sha.update(buf, 0, read);
                    long now = System.currentTimeMillis();
                    if (now - lastEmit >= 200 || (total > 0 && received >= total)) {
                        lastEmit = now;
                        synchronized (this) {
                            receivedBytes = received;
                            if (total > 0) totalBytes = total;
                        }
                        emit();
                    }
                }
            }
            if (expectedSize > 0 && received != expectedSize) {
                throw new IOException("下载字节数与清单不一致");
            }
            synchronized (this) {
                receivedBytes = received;
                if (totalBytes <= 0) totalBytes = received;
            }
            emit();
            return toHex(sha.digest());
        } finally {
            activeConn = null;
            conn.disconnect();
        }
    }

    private static HttpURLConnection openDownload(String rawUrl) throws IOException {
        String current = rawUrl;
        for (int hops = 0; hops <= MAX_REDIRECTS; hops++) {
            if (!isAllowedDownloadUrl(current)) {
                throw new IOException("不允许的更新下载地址");
            }
            HttpURLConnection conn = (HttpURLConnection) new URL(current).openConnection();
            conn.setInstanceFollowRedirects(false);
            conn.setConnectTimeout(10000);
            conn.setReadTimeout(30000);
            conn.setRequestProperty("User-Agent", "Linzhuo-Android-Updater");
            int code = conn.getResponseCode();
            if (code == 301 || code == 302 || code == 303 || code == 307 || code == 308) {
                String loc = conn.getHeaderField("Location");
                conn.disconnect();
                if (loc == null || loc.isEmpty()) throw new IOException("下载跳转缺少目标地址");
                current = new URL(new URL(current), loc).toString();
                continue;
            }
            return conn;
        }
        throw new IOException("下载跳转次数过多");
    }

    static Release fetchLatestRelease(String currentVersion, String[] signedManifestUrls, String githubUrl, String publicKeyB64) throws Exception {
        Exception manifestFailure = null;
        if (signedManifestUrls != null) {
            for (String manifestUrl : signedManifestUrls) {
                if (manifestUrl == null || manifestUrl.isEmpty()) continue;
                try {
                    byte[] data = httpGet(manifestUrl, MAX_MANIFEST_BYTES, false, false);
                    Release verified = parseSignedManifest(data, publicKeyB64);
                    return isNewerVersion(verified.version, currentVersion) ? verified : null;
                } catch (Exception err) {
                    manifestFailure = err;
                }
            }
        }
        if (githubUrl != null && !githubUrl.isEmpty()) {
            try {
                byte[] data = httpGet(githubUrl, MAX_GITHUB_RELEASES_BYTES, true, false);
                Release candidate = parseGitHubReleases(new String(data, StandardCharsets.UTF_8), currentVersion);
                if (candidate == null) return null;
                if (candidate.sha256.isEmpty() && candidate.url.endsWith(".apk")) {
                    // Best-effort companion .sha256 lookup when GitHub digest is absent.
                    try {
                        byte[] shaData = httpGet(candidate.url + ".sha256", MAX_SHA_BYTES, false, true);
                        String parsedSha = parseSha256File(new String(shaData, StandardCharsets.UTF_8));
                        if (!parsedSha.isEmpty()) {
                            return new Release(candidate.version, candidate.url, parsedSha, candidate.size,
                                    candidate.notes, candidate.source, false, candidate.pageUrl);
                        }
                    } catch (Exception ignored) { }
                }
                return candidate;
            } catch (Exception ghErr) {
                throw ghErr;
            }
        }
        if (manifestFailure != null) throw manifestFailure;
        return null;
    }

    private static byte[] httpGet(String rawUrl, int maxBytes, boolean githubApi, boolean followRedirects) throws IOException {
        String current = rawUrl;
        for (int hops = 0; hops <= (followRedirects ? MAX_REDIRECTS : 0); hops++) {
            URL parsed = new URL(current);
            if (!"https".equalsIgnoreCase(parsed.getProtocol())) {
                throw new IOException("更新请求仅支持 HTTPS");
            }
            if (followRedirects && !isAllowedDownloadUrl(current)) {
                throw new IOException("不允许的跳转地址");
            }
            HttpURLConnection conn = (HttpURLConnection) parsed.openConnection();
            conn.setInstanceFollowRedirects(false);
            conn.setConnectTimeout(8000);
            conn.setReadTimeout(12000);
            conn.setRequestProperty("User-Agent", "Linzhuo-Android-Updater");
            if (githubApi) {
                conn.setRequestProperty("Accept", "application/vnd.github+json");
            }
            try {
                int code = conn.getResponseCode();
                if (followRedirects && (code == 301 || code == 302 || code == 303 || code == 307 || code == 308)) {
                    String loc = conn.getHeaderField("Location");
                    if (loc == null || loc.isEmpty()) throw new IOException("跳转地址无效");
                    current = new URL(parsed, loc).toString();
                    continue;
                }
                if (code != 200) throw new IOException("HTTP " + code);
                try (InputStream in = conn.getInputStream()) {
                    ByteArrayOutputStream out = new ByteArrayOutputStream();
                    byte[] buf = new byte[8192];
                    int read;
                    while ((read = in.read(buf)) != -1) {
                        if (out.size() + read > maxBytes) throw new IOException("响应体积过大");
                        out.write(buf, 0, read);
                    }
                    return out.toByteArray();
                }
            } finally {
                conn.disconnect();
            }
        }
        throw new IOException("跳转次数过多");
    }

    /** Verifies an Ed25519-signed envelope identical to cmd/linzhuo-release/main.go. */
    static Release parseSignedManifest(byte[] envelopeBytes, String publicKeyB64) throws Exception {
        if (envelopeBytes == null || envelopeBytes.length == 0 || envelopeBytes.length > MAX_MANIFEST_BYTES) {
            throw new IllegalArgumentException("更新清单大小无效");
        }
        String raw = new String(envelopeBytes, StandardCharsets.UTF_8);
        JSONObject env = new JSONObject(raw);
        String signature = env.getString("signature");
        String rawManifest = extractRawJsonObjectField(raw, "manifest");
        if (rawManifest == null) {
            throw new IllegalArgumentException("更新清单格式无效");
        }
        if (!Ed25519Verify.verifyBase64(publicKeyB64, rawManifest.getBytes(StandardCharsets.UTF_8), signature)) {
            throw new SecurityException("更新清单 Ed25519 签名验证失败");
        }
        JSONObject m = new JSONObject(rawManifest);
        String version = m.getString("version").trim();
        if (!SEMVER.matcher(version).matches()) throw new IllegalArgumentException("清单版本号无效");
        String url = m.getString("url").trim();
        if (!isAllowedManifestApkUrl(url)) throw new IllegalArgumentException("清单下载地址不在受信任域名范围内");
        String sha = m.getString("sha256").trim().toLowerCase(Locale.ROOT);
        if (!SHA256_HEX.matcher(sha).matches()) throw new IllegalArgumentException("清单 SHA-256 格式无效");
        long size = m.getLong("size");
        if (size <= 0 || size > MAX_APK_BYTES) throw new IllegalArgumentException("清单文件大小无效");
        String notes = m.optString("notes", "").trim();
        return new Release(version, url, sha, size, notes, "mirror", true, OFFICIAL_PAGE_URL);
    }

    static Release parseGitHubReleases(String jsonArrayText, String currentVersion) throws JSONException {
        JSONArray list = new JSONArray(jsonArrayText);
        Release best = null;
        for (int i = 0; i < list.length(); i++) {
            JSONObject rel = list.optJSONObject(i);
            if (rel == null || rel.optBoolean("draft") || rel.optBoolean("prerelease")) continue;
            String tag = rel.optString("tag_name", "").trim();
            Matcher m = ANDROID_TAG.matcher(tag);
            if (!m.matches()) continue;
            String ver = m.group(1);
            if (!isNewerVersion(ver, currentVersion)) continue;
            if (best != null && !isNewerVersion(ver, best.version)) continue;

            JSONArray assets = rel.optJSONArray("assets");
            if (assets == null) continue;
            String expectedName = "Linzhuo-android-" + ver + ".apk";
            for (int j = 0; j < assets.length(); j++) {
                JSONObject asset = assets.optJSONObject(j);
                if (asset == null || !expectedName.equals(asset.optString("name"))) continue;
                String downloadUrl = asset.optString("browser_download_url", "").trim();
                if (!isAllowedManifestApkUrl(downloadUrl)) continue;
                long size = asset.optLong("size", 0);
                if (size <= 0 || size > MAX_APK_BYTES) continue;
                String digest = asset.optString("digest", "").trim();
                String sha = "";
                if (digest.toLowerCase(Locale.ROOT).startsWith("sha256:")) {
                    String hex = digest.substring(7).trim();
                    if (SHA256_HEX.matcher(hex).matches()) sha = hex.toLowerCase(Locale.ROOT);
                }
                String pageUrl = rel.optString("html_url", OFFICIAL_PAGE_URL).trim();
                if (!pageUrl.startsWith("https://github.com/manibookmark/linzhuo-remote/")) {
                    pageUrl = OFFICIAL_PAGE_URL;
                }
                best = new Release(ver, downloadUrl, sha, size, trimReleaseNotes(rel.optString("body", "")),
                        "github", false, pageUrl);
                break;
            }
        }
        return best;
    }

    static String parseSha256File(String content) {
        if (content == null) return "";
        String first = content.trim().split("\\s+")[0];
        return SHA256_HEX.matcher(first).matches() ? first.toLowerCase(Locale.ROOT) : "";
    }

    static String trimReleaseNotes(String raw) {
        if (raw == null) return "";
        String clean = raw.replace("\r\n", "\n").trim();
        if (clean.length() > 800) {
            clean = clean.substring(0, 800).trim() + "…";
        }
        return clean;
    }

    /** Extracts the exact raw JSON object substring for a top-level key without re-serializing. */
    static String extractRawJsonObjectField(String json, String key) {
        int n = json.length();
        int i = skipWs(json, 0);
        if (i >= n || json.charAt(i) != '{') return null;
        i++;
        while (i < n) {
            i = skipWs(json, i);
            if (i >= n) return null;
            if (json.charAt(i) == '}') return null;
            if (json.charAt(i) != '"') return null;
            int keyEnd = scanStringEnd(json, i);
            if (keyEnd < 0) return null;
            String fieldName;
            try {
                fieldName = new JSONObject("{\"k\":" + json.substring(i, keyEnd) + "}").getString("k");
            } catch (JSONException bad) {
                return null;
            }
            i = skipWs(json, keyEnd);
            if (i >= n || json.charAt(i) != ':') return null;
            i = skipWs(json, i + 1);
            if (i >= n) return null;
            int valStart = i;
            int valEnd = scanValueEnd(json, valStart);
            if (valEnd < 0) return null;
            if (key.equals(fieldName)) {
                return json.charAt(valStart) == '{' ? json.substring(valStart, valEnd) : null;
            }
            i = skipWs(json, valEnd);
            if (i < n && json.charAt(i) == ',') {
                i++;
            } else if (i < n && json.charAt(i) == '}') {
                return null;
            } else {
                return null;
            }
        }
        return null;
    }

    private static int skipWs(String s, int i) {
        while (i < s.length()) {
            char c = s.charAt(i);
            if (c != ' ' && c != '\t' && c != '\r' && c != '\n') break;
            i++;
        }
        return i;
    }

    private static int scanStringEnd(String s, int start) {
        if (start >= s.length() || s.charAt(start) != '"') return -1;
        for (int i = start + 1; i < s.length(); i++) {
            char c = s.charAt(i);
            if (c == '\\') {
                i++;
                if (i >= s.length()) return -1;
            } else if (c == '"') {
                return i + 1;
            }
        }
        return -1;
    }

    private static int scanValueEnd(String s, int start) {
        if (start >= s.length()) return -1;
        char c = s.charAt(start);
        if (c == '"') return scanStringEnd(s, start);
        if (c == '{' || c == '[') {
            int depth = 0;
            for (int i = start; i < s.length(); i++) {
                char ch = s.charAt(i);
                if (ch == '"') {
                    int end = scanStringEnd(s, i);
                    if (end < 0) return -1;
                    i = end - 1;
                } else if (ch == '{' || ch == '[') {
                    depth++;
                } else if (ch == '}' || ch == ']') {
                    depth--;
                    if (depth == 0) return i + 1;
                }
            }
            return -1;
        }
        int i = start;
        while (i < s.length()) {
            char ch = s.charAt(i);
            if (ch == ',' || ch == '}' || ch == ']' || ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n') break;
            i++;
        }
        return i > start ? i : -1;
    }

    static boolean isAllowedManifestApkUrl(String raw) {
        if (raw == null || raw.isEmpty()) return false;
        try {
            URL u = new URL(raw);
            if (!"https".equalsIgnoreCase(u.getProtocol()) || u.getUserInfo() != null
                    || u.getQuery() != null || u.getRef() != null) {
                return false;
            }
            String host = u.getHost().toLowerCase(Locale.ROOT);
            String path = u.getPath();
            if (path == null || !path.endsWith(".apk") || path.contains("..") || path.contains("\\")) {
                return false;
            }
            if ("yl.zj-ai.cn".equals(host)) {
                return path.startsWith("/linzhuo/downloads/");
            }
            if ("github.com".equals(host)) {
                return path.startsWith("/manibookmark/linzhuo-remote/releases/download/");
            }
            return false;
        } catch (Exception bad) {
            return false;
        }
    }

    static boolean isAllowedDownloadUrl(String raw) {
        if (raw == null || raw.isEmpty()) return false;
        try {
            URL u = new URL(raw);
            if (!"https".equalsIgnoreCase(u.getProtocol()) || u.getUserInfo() != null) {
                return false;
            }
            String host = u.getHost().toLowerCase(Locale.ROOT);
            String path = u.getPath();
            if (path == null || path.contains("..") || path.contains("\\")) return false;
            if ("yl.zj-ai.cn".equals(host)) {
                return path.startsWith("/linzhuo/downloads/") && (path.endsWith(".apk") || path.endsWith(".apk.sha256"));
            }
            if ("github.com".equals(host)) {
                return path.startsWith("/manibookmark/linzhuo-remote/releases/download/");
            }
            return host.endsWith(".githubusercontent.com");
        } catch (Exception bad) {
            return false;
        }
    }

    static boolean isNewerVersion(String candidate, String current) {
        int[] a = parseSemver(candidate);
        int[] b = parseSemver(current);
        if (a == null || b == null) return false;
        for (int i = 0; i < 3; i++) {
            if (a[i] != b[i]) return a[i] > b[i];
        }
        return false;
    }

    private static int[] parseSemver(String raw) {
        if (raw == null) return null;
        String clean = raw.trim();
        if (clean.startsWith("v")) clean = clean.substring(1);
        Matcher m = SEMVER.matcher(clean);
        if (!m.matches()) return null;
        try {
            return new int[]{
                    Integer.parseInt(m.group(1)),
                    Integer.parseInt(m.group(2)),
                    Integer.parseInt(m.group(3))
            };
        } catch (NumberFormatException overflow) {
            return null;
        }
    }

    private static String toHex(byte[] bytes) {
        StringBuilder sb = new StringBuilder(bytes.length * 2);
        for (byte b : bytes) {
            sb.append(Character.forDigit((b >> 4) & 0xf, 16))
                    .append(Character.forDigit(b & 0xf, 16));
        }
        return sb.toString();
    }

    private static void cleanupOldApks(File dir) {
        File[] files = dir.listFiles();
        if (files == null) return;
        Arrays.sort(files, (a, b) -> Long.compare(b.lastModified(), a.lastModified()));
        for (File file : files) {
            if (file.getName().endsWith(".part") || file.getName().endsWith(".apk")) {
                deleteQuietly(file);
            }
        }
    }

    private static void deleteQuietly(File file) {
        if (file != null && file.exists()) {
            //noinspection ResultOfMethodCallIgnored
            file.delete();
        }
    }

    private static String friendlyError(Throwable err) {
        String msg = err.getMessage();
        if (msg == null || msg.trim().isEmpty()) return err.getClass().getSimpleName();
        return msg.length() > 140 ? msg.substring(0, 140) + "…" : msg;
    }

    void shutdown() {
        cancel();
        worker.shutdownNow();
    }
}
