package com.wails.app;

import android.app.Activity;
import android.content.Intent;
import android.net.Uri;
import android.webkit.MimeTypeMap;
import androidx.core.content.FileProvider;
import java.io.File;
import java.io.FileNotFoundException;
import java.util.ArrayList;
import java.util.Locale;
import org.json.JSONArray;
import org.json.JSONException;

/**
 * Hands files TDrive wrote to the system share chooser. The FileProvider only
 * exports the folder listed in res/xml/file_paths.xml, so a path from anywhere
 * else is refused there rather than checked a second time here.
 */
final class FileShare {
    private FileShare() {
    }

    static void open(Activity activity, JSONArray paths) throws JSONException, FileNotFoundException {
        if (paths.length() == 0) throw new IllegalArgumentException("nothing to share");
        ArrayList<Uri> files = new ArrayList<>();
        String type = null;
        for (int i = 0; i < paths.length(); i++) {
            File file = new File(paths.getString(i));
            if (!file.isFile()) throw new FileNotFoundException(file.getName());
            files.add(FileProvider.getUriForFile(activity, activity.getPackageName() + ".fileprovider", file));
            type = commonType(type, typeOf(file.getName()));
        }
        Intent send = new Intent(files.size() == 1 ? Intent.ACTION_SEND : Intent.ACTION_SEND_MULTIPLE);
        send.setType(type);
        if (files.size() == 1) send.putExtra(Intent.EXTRA_STREAM, files.get(0));
        else send.putParcelableArrayListExtra(Intent.EXTRA_STREAM, files);
        send.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);
        activity.startActivity(Intent.createChooser(send, null));
    }

    private static String typeOf(String name) {
        String extension = name.substring(name.lastIndexOf('.') + 1).toLowerCase(Locale.ROOT);
        String type = MimeTypeMap.getSingleton().getMimeTypeFromExtension(extension);
        return type != null ? type : "application/octet-stream";
    }

    /** The narrowest type covering both: photos stay "image/*" for apps that only take images. */
    static String commonType(String current, String next) {
        if (current == null || current.equals(next)) return next;
        String family = next.substring(0, next.indexOf('/') + 1);
        return current.startsWith(family) ? family + "*" : "*/*";
    }
}
