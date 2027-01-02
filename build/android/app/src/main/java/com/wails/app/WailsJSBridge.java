package com.wails.app;

import android.util.Log;
import java.io.FileNotFoundException;
import java.util.Locale;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import android.content.Context;
import android.content.Intent;
import android.webkit.WebView;
import androidx.core.content.ContextCompat;
import com.wails.app.BuildConfig;
import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

/**
 * WailsJSBridge carries calls from the web frontend to the Go backend. The page
 * reaches it as `window.wails`, which AppPage.bridgeScript() builds on a message
 * channel that only TDrive's own page is given.
 */
public class WailsJSBridge {
    private static final String TAG = "WailsJSBridge";
    private static final boolean DEBUG = BuildConfig.DEBUG;
    // Pooled threads avoid unbounded thread creation under high call volume.
    private static final ExecutorService executor = Executors.newCachedThreadPool();
    // Messages arrive on the UI thread. One worker keeps them in order.
    private static final ExecutorService messages = Executors.newSingleThreadExecutor();

    private final WailsBridge bridge;
    private final WebView webView;
    private MobilePlayerControls playerControls;
    private boolean playerControlsForeground;

    public WailsJSBridge(WailsBridge bridge, WebView webView) {
        this.bridge = bridge;
        this.webView = webView;
    }

    /** Takes one ["method", ...arguments] message from the page. */
    void receive(final String message) {
        if (message == null) return;
        messages.execute(() -> {
            try {
                dispatch(new JSONArray(message));
            } catch (Exception e) {
                Log.w(TAG, "Invalid bridge message", e);
            }
        });
    }

    private void dispatch(JSONArray call) throws JSONException {
        String method = call.getString(0);
        String first = call.optString(1);
        String second = call.optString(2);
        switch (method) {
            case "invoke": invoke(first); break;
            case "log": log(first, second); break;
            case "invokeAsync": invokeAsync(first, second); break;
            case "pickFolder": pickFolder(first); break;
            case "materializeFiles": materializeFiles(first, second); break;
            case "releaseFiles": releaseFiles(first, second); break;
            case "photoBackupAccess": photoBackupAccess(first); break;
            case "requestPhotoBackupAccess": requestPhotoBackupAccess(first); break;
            case "photoBackupPolicyStatus": photoBackupPolicyStatus(first); break;
            case "pickPhotoBackupFolder": pickPhotoBackupFolder(first); break;
            case "listPhotoBackupAssets": listPhotoBackupAssets(first, second); break;
            case "materializePhotoBackupAsset": materializePhotoBackupAsset(first, second); break;
            case "releasePhotoBackupAsset": releasePhotoBackupAsset(first, second); break;
            case "saveToDownloads": saveToDownloads(first, second); break;
            case "shareFiles": shareFiles(first, second); break;
            case "postNotification": postNotification(first, second); break;
            case "foregroundService": foregroundService(first, second); break;
            default: Log.w(TAG, "Unknown bridge method: " + method);
        }
    }

    void mobilePlayer(final String callbackId, final String payload) {
        if (callbackId == null || callbackId.length() > 128 || payload == null || payload.length() > 4096) return;
        webView.post(() -> {
            JSONObject reply = new JSONObject();
            try {
                MainActivity host = activity();
                if (!playerControlsForeground || host == null || host.isFinishing() || host.isDestroyed()) throw new IllegalStateException("Player controls unavailable");
                if (playerControls == null) playerControls = new MobilePlayerControls(host);
                reply.put("callbackId", callbackId).put("result", playerControls.execute(new JSONObject(payload))).put("error", JSONObject.NULL);
            } catch (Exception error) {
                try { reply.put("callbackId", callbackId).put("result", JSONObject.NULL).put("error", error.getMessage()); }
                catch (Exception ignored) { return; }
            }
            webView.evaluateJavascript("window.__tdrivePlayerReply && window.__tdrivePlayerReply(" + reply.toString() + ");", null);
        });
    }

    void resumePlayerControls() {
        playerControlsForeground = true;
        webView.evaluateJavascript("window.dispatchEvent(new Event('tdrive:player-controls-active'));", null);
    }

    void releasePlayerControls() {
        playerControlsForeground = false;
        if (playerControls != null) {
            String session = playerControls.activeSession();
            playerControls.restore();
            if (session != null) webView.evaluateJavascript("window.dispatchEvent(new CustomEvent('tdrive:player-controls-ended',{detail:{session:" + JSONObject.quote(session) + "}}));", null);
        }
    }

    /**
     * Send a message to Go. Nothing is returned to the page.
     * Called from JavaScript: wails.invoke(message)
     *
     * @param message The message to send
     */
    public void invoke(String message) {
        if (DEBUG) Log.d(TAG, "Invoke called: " + message);
        bridge.handleMessage(message);
    }

    /**
     * Send a message to Go asynchronously.
     * The response will be sent back via a callback.
     * Called from JavaScript: wails.invokeAsync(callbackId, message)
     *
     * @param callbackId The callback ID to use for the response
     * @param message The message to send (JSON string)
     */
    public void invokeAsync(final String callbackId, final String payload) {
        if (DEBUG) Log.d(TAG, "InvokeAsync called: " + payload);

        // Handle off the JS thread so we don't block the WebView.
        executor.execute(() -> {
            try {
                String response = bridge.handleRuntimeCall(payload);
                sendCallback(callbackId, response, null);
            } catch (Exception e) {
                Log.e(TAG, "Error in async invoke", e);
                sendCallback(callbackId, null, e.getMessage());
            }
        });
    }

    /**
     * Ask the system for a folder and answer with what it holds.
     *
     * Called from JavaScript: wails.pickFolder(callbackId)
     *
     * This exists because Wails refuses directory selection on Android: the
     * Storage Access Framework hands back document-tree URIs rather than
     * filesystem paths, and its dialog API has nowhere to put one. The answer is
     * a manifest, {"root":"Holiday","files":[{"id","rel","size"}]}, so a folder
     * of any size costs a walk rather than a second copy of itself on disk. The
     * uploader then asks for the bytes a batch at a time, through
     * materializeFiles, and gives them back through releaseFiles.
     *
     * An empty string means the picker was dismissed, and only that: an empty
     * folder answers with a manifest holding no files.
     */
    public void pickFolder(final String callbackId) {
        final MainActivity activity = activity();
        if (activity == null) {
            sendCallback(callbackId, null, "folder picker unavailable");
            return;
        }
        activity.runOnUiThread(() -> activity.launchFolderPicker(callbackId));
    }

    /**
     * Copy a batch of the picked folder's files into the cache and answer with
     * {"paths":{"<id>":"/abs/path"}}, so only the files about to be uploaded sit
     * on disk. An id that will not open is left out of the map.
     *
     * Called from JavaScript: wails.materializeFiles(callbackId, idsJson)
     */
    public void materializeFiles(final String callbackId, final String idsJson) {
        final MainActivity activity = activity();
        if (activity == null) {
            sendCallback(callbackId, null, "folder picker unavailable");
            return;
        }
        activity.materializeFiles(callbackId, idsJson);
    }

    /**
     * Drop the cached copies of a batch once it has uploaded. Answers with an
     * empty string, and is happy with ids that were never copied.
     *
     * Called from JavaScript: wails.releaseFiles(callbackId, idsJson)
     */
    public void releaseFiles(final String callbackId, final String idsJson) {
        final MainActivity activity = activity();
        if (activity == null) {
            sendCallback(callbackId, "", null);
            return;
        }
        activity.releaseFiles(callbackId, idsJson);
    }

    /** Read the current photo/video library grant without opening a dialog. */
    public void photoBackupAccess(final String callbackId) {
        MainActivity activity = activity();
        if (activity == null) { sendCallback(callbackId, null, "media library unavailable"); return; }
        sendCallback(callbackId, activity.photoBackupAccess().toString(), null);
    }

    /** Ask only for the system media permissions appropriate for this Android version. */
    public void requestPhotoBackupAccess(final String callbackId) {
        MainActivity activity = activity();
        if (activity == null) { sendCallback(callbackId, null, "media library unavailable"); return; }
        activity.requestPhotoBackupAccess(callbackId);
    }

    /** Current network and battery constraints; this does not schedule work. */
    public void photoBackupPolicyStatus(final String callbackId) {
        MainActivity activity = activity();
        if (activity == null) { sendCallback(callbackId, null, "media policy unavailable"); return; }
        sendCallback(callbackId, activity.photoBackupPolicyStatus().toString(), null);
    }

    /**
     * Ask for a folder to back up and answer with the source it becomes, as
     * {"id","name","root","kind"} -- or "" when the picker was dismissed. This
     * is not pickFolder: that one is the import picker, and it holds a document
     * tree that a backup pick must not disturb.
     */
    public void pickPhotoBackupFolder(final String callbackId) {
        MainActivity activity = activity();
        if (activity == null) { sendCallback(callbackId, null, "folder picker unavailable"); return; }
        activity.runOnUiThread(() -> activity.pickPhotoBackupFolder(callbackId));
    }

    /** Return one bounded page of photo/video assets; paths are deliberately omitted. */
    public void listPhotoBackupAssets(final String callbackId, final String requestJson) {
        MainActivity activity = activity();
        if (activity == null) { sendCallback(callbackId, null, "media library unavailable"); return; }
        activity.listPhotoBackupAssets(callbackId, requestJson);
    }

    /** Stage exactly one durable MediaStore asset for an upload. */
    public void materializePhotoBackupAsset(final String callbackId, final String requestJson) {
        MainActivity activity = activity();
        if (activity == null) { sendCallback(callbackId, null, "media library unavailable"); return; }
        activity.materializePhotoBackupAsset(callbackId, requestJson);
    }

    /** Delete the single staged copy after its upload completes. */
    public void releasePhotoBackupAsset(final String callbackId, final String requestJson) {
        MainActivity activity = activity();
        if (activity == null) { sendCallback(callbackId, "", null); return; }
        activity.releasePhotoBackupAsset(callbackId, requestJson);
    }

    /**
     * Move a finished download into the phone's public Downloads folder and
     * answer {"location":"Download/plan.pdf"} with the name it really got,
     * which is not always the name it asked for. The path may be a file or a
     * whole folder, and the sandbox copy is gone once every byte has landed.
     *
     * Called from JavaScript: wails.saveToDownloads(callbackId, json)
     * with json {"path":"/data/.../files/TDrive/Downloads/plan.pdf"}.
     */
    public void saveToDownloads(final String callbackId, final String json) {
        final MainActivity activity = activity();
        if (activity == null) {
            sendCallback(callbackId, null, "cannot save to Downloads right now");
            return;
        }
        activity.saveToDownloads(callbackId, json);
    }

    /**
     * Open one share chooser for files TDrive fetched into its sandbox. Answers
     * "" once the chooser is up, "not_found" when a copy has been removed, or
     * the reason it could not open.
     *
     * Called from JavaScript: wails.shareFiles(callbackId, json)
     * with json ["/data/.../files/TDrive/Downloads/.shared/1/plan.pdf"].
     */
    public void shareFiles(final String callbackId, final String json) {
        final MainActivity activity = activity();
        if (activity == null) {
            sendCallback(callbackId, null, "sharing is not available right now");
            return;
        }
        activity.runOnUiThread(() -> {
            try {
                FileShare.open(activity, new JSONArray(json));
                sendCallback(callbackId, "", null);
            } catch (FileNotFoundException e) {
                sendCallback(callbackId, null, "not_found");
            } catch (Exception e) {
                Log.e(TAG, "share failed", e);
                String why = e.getMessage();
                sendCallback(callbackId, null, why == null || why.isEmpty() ? "could not open the share sheet" : why);
            }
        });
    }

    /**
     * Keep the process alive while transfers run, and say what they are doing.
     *
     * Called from JavaScript: wails.foregroundService(callbackId, json) with
     * json {"running":true,"title":"Uploading 3 files","text":"2 min left",
     * "progress":42,"detail":"IMG_0042.HEIC","filesDone":3,"filesTotal":12},
     * or {"running":false} to let the process be killable again. Progress is a
     * percentage, or negative where nothing is known yet.
     *
     * {"running":false,"outcome":"complete","title":"...","text":"..."} also
     * leaves a dismissible line behind saying how the work ended; "stopped" is
     * the same thing for work that did not finish. Every key past "running" is
     * optional and read with a default, so a page that sends a field this host
     * has never heard of is not an error and a host that predates a field
     * behaves exactly as it did before the field existed. That is the whole
     * extension mechanism: the payload grows, the method never does.
     *
     * Sending the same shape for the first call and every update is deliberate:
     * whether the service is already up is Android's business, not the page's,
     * and startForegroundService on a running service is simply how its
     * notification is replaced. One method, one state machine, no way for the
     * two sides to disagree about what is running.
     *
     * This deliberately does not ask for POST_NOTIFICATIONS here. The service
     * runs and the process survives whether or not the notification is visible
     * -- and where it is denied, Android still lists the app under the Task
     * Manager's running apps. A permission dialog thrown up the instant someone
     * taps Upload is the kind that gets dismissed, and on Android 13+ a second
     * dismissal is permanent, so the one good chance to ask is not here. It is
     * the next time the user comes back to the app, having just had a transfer
     * run behind their back with nothing to show for it; the activity owns that
     * moment, and all this does is tell it the moment has been earned. Once the
     * permission is granted the notification simply appears, because every
     * coalesced update re-posts it.
     */
    /**
     * Posts one notification that is not about work in flight.
     *
     * Called from JavaScript: wails.postNotification(callbackId, json) with
     * {"kind":"problem","title":"Couldn't back up 3 items","text":"...",
     *  "action":{"id":"backup:retry","label":"Retry"},"route":"transfers"}.
     * "kind" is "problem" or "done"; everything past it is optional and read
     * with a default, the same extension mechanism foregroundService uses.
     *
     * Separate from foregroundService because it is a separate thing: that one
     * describes a running service and its single ongoing row, this one leaves
     * a row behind for something that already happened. Folding them together
     * would mean a page that wants to report a failure mid-transfer having to
     * describe the service it is not trying to change.
     */
    public void postNotification(final String callbackId, final String json) {
        final MainActivity activity = activity();
        if (activity == null) {
            sendCallback(callbackId, null, "notifications unavailable");
            return;
        }
        try {
            JSONObject options = new JSONObject(json);
            String title = options.optString("title", "");
            if (title.isEmpty()) {
                sendCallback(callbackId, null, "a notification needs a title");
                return;
            }
            String text = options.optString("text", "");
            String route = options.optString("route", WailsForegroundService.ROUTE_TRANSFERS);
            if ("problem".equals(options.optString("kind", "problem"))) {
                WailsForegroundService.postProblem(activity, title, text,
                        action(options, "id"), action(options, "label"), route);
            } else {
                WailsForegroundService.postSummary(activity, title, text, false, route);
            }
            sendCallback(callbackId, "", null);
        } catch (Exception e) {
            Log.e(TAG, "postNotification failed", e);
            sendCallback(callbackId, null, "could not post that notification");
        }
    }

    /** One field of the optional "action" object, or "" where there is none. */
    private static String action(JSONObject options, String field) {
        JSONObject spec = options.optJSONObject("action");
        return spec == null ? "" : spec.optString(field, "");
    }

    public void foregroundService(final String callbackId, final String json) {
        final MainActivity activity = activity();
        if (activity == null) {
            sendCallback(callbackId, null, "background service unavailable");
            return;
        }
        try {
            JSONObject options = new JSONObject(json);
            if (!options.optBoolean("running", false)) {
                String outcome = options.optString("outcome", "");
                // Posted before the service goes, so the summary is already in
                // the shade as the ongoing row leaves it, rather than after a
                // gap in which the user is told nothing at all.
                if (!outcome.isEmpty()) {
                    WailsForegroundService.postSummary(activity,
                            options.optString("title", "Transfers finished"),
                            options.optString("text", ""),
                            !"complete".equals(outcome));
                }
                activity.stopService(new Intent(activity, WailsForegroundService.class));
                sendCallback(callbackId, "", null);
                return;
            }
            Intent intent = new Intent(activity, WailsForegroundService.class)
                    .setAction(WailsForegroundService.ACTION_START)
                    .putExtra(WailsForegroundService.EXTRA_TITLE, options.optString("title", "Transferring files"))
                    .putExtra(WailsForegroundService.EXTRA_TEXT, options.optString("text", ""))
                    .putExtra(WailsForegroundService.EXTRA_PROGRESS, options.optInt("progress", -1))
                    .putExtra(WailsForegroundService.EXTRA_DETAIL, options.optString("detail", ""))
                    .putExtra(WailsForegroundService.EXTRA_FILES_DONE, options.optInt("filesDone", 0))
                    .putExtra(WailsForegroundService.EXTRA_FILES_TOTAL, options.optInt("filesTotal", 0))
                    // One optional button, described by the page: {"action":
                    // {"id":"backup:pause","label":"Pause"}}. Absent is a
                    // notification without one, exactly as before.
                    .putExtra(WailsForegroundService.EXTRA_ACTION_ID, action(options, "id"))
                    .putExtra(WailsForegroundService.EXTRA_ACTION_LABEL, action(options, "label"));
            ContextCompat.startForegroundService(activity, intent);
            activity.noteBackgroundTransferRunning();
            sendCallback(callbackId, "", null);
        } catch (Exception e) {
            // Android 12+ throws ForegroundServiceStartNotAllowedException when
            // the app is no longer in the foreground. Nothing above can recover
            // from that, but the transfer itself is still running and must not
            // be taken down with it, so the failure is reported and dropped.
            Log.e(TAG, "foregroundService failed", e);
            sendCallback(callbackId, null, "could not keep transfers running in the background");
        }
    }

    private MainActivity activity() {
        Context context = webView.getContext();
        return context instanceof MainActivity ? (MainActivity) context : null;
    }

    /**
     * Log a message from JavaScript to Android's logcat
     * Called from JavaScript: wails.log(level, message)
     *
     * @param level The log level (debug, info, warn, error)
     * @param message The message to log
     */
    public void log(String level, String message) {
        switch (level.toLowerCase(Locale.ROOT)) {
            case "debug":
                Log.d(TAG + "/JS", message);
                break;
            case "info":
                Log.i(TAG + "/JS", message);
                break;
            case "warn":
                Log.w(TAG + "/JS", message);
                break;
            case "error":
                Log.e(TAG + "/JS", message);
                break;
            default:
                Log.v(TAG + "/JS", message);
                break;
        }
    }

    /**
     * Send a callback response to JavaScript
     */
    /** Package visible so the activity can answer a picker it launched. */
    void sendCallback(String callbackId, String result, String error) {
        final String js;
        if (error != null) {
            js = String.format(
                    "window._wailsAndroidCallback && window._wailsAndroidCallback('%s', null, '%s');",
                    escapeJsString(callbackId),
                    escapeJsString(error)
            );
        } else {
            js = String.format(
                    "window._wailsAndroidCallback && window._wailsAndroidCallback('%s', '%s', null);",
                    escapeJsString(callbackId),
                    escapeJsString(result != null ? result : "")
            );
        }

        webView.post(() -> webView.evaluateJavascript(js, null));
    }

    private String escapeJsString(String str) {
        if (str == null) return "";
        return str.replace("\\", "\\\\")
                .replace("'", "\\'")
                .replace("\n", "\\n")
                .replace("\r", "\\r")
                // JS line terminators (U+2028/U+2029) must be escaped too; built via
                // (char) casts so the Java lexer does not reinterpret them as newlines.
                .replace(String.valueOf((char) 0x2028), "\\u2028")
                .replace(String.valueOf((char) 0x2029), "\\u2029");
    }
}
