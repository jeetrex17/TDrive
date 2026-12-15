package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"TDrive/backend/daemon"
	"TDrive/backend/datadir"
	fileservice "TDrive/backend/services/file"
)

// tdrive import fetches http(s) links on this machine with the same network
// policy, size limits and staging rules as the app's URL import (public
// addresses only, checked redirects, cache reserve, private staging), then
// hands each staged file to the daemon exactly like "tdrive put".

const importCLIMaxURLs = 100

// importLog receives progress; JSON mode silences it.
var importLog io.Writer = os.Stderr

func importEventHandler() daemon.EventHandler {
	if importLog == io.Discard {
		return nil
	}
	return printTransferEvent
}

// importJSONResult is the data of "tdrive import --json".
type importJSONResult struct {
	Results  []importResult `json:"results"`
	Imported int            `json:"imported"`
	Failed   int            `json:"failed"`
}

func runMachineImport(args []string, opts cliOptions) error {
	if err := requireDriveID(opts); err != nil {
		return err
	}
	previous := importLog
	importLog = io.Discard
	defer func() { importLog = previous }()
	results, err := importURLs(args)
	if err != nil {
		return err
	}
	data := importJSONResult{Results: results}
	for _, result := range results {
		if result.OK {
			data.Imported++
		} else {
			data.Failed++
		}
	}
	return jsonSuccess("import", data)
}

type importOptions struct {
	urls      []string
	dest      string
	encrypt   bool
	extract   bool
	preset    string
	keepGoing bool
}

// importResult is one line of "tdrive import --json" output.
type importResult struct {
	URL   string `json:"url"`
	OK    bool   `json:"ok"`
	Name  string `json:"name,omitempty"`
	Path  string `json:"path,omitempty"`
	Size  int64  `json:"size,omitempty"`
	Error string `json:"error,omitempty"`
}

func parseImportArgs(args []string) (importOptions, error) {
	usage := errors.New("usage: tdrive import [-e] [--extract] [--dest remote-folder] [--preset best|smallest|audio|<height>p] [--keep-going] <url>...")
	opts := importOptions{preset: "best"}
	for index := 0; index < len(args); index++ {
		arg := args[index]
		value := ""
		if name, inline, ok := strings.Cut(arg, "="); ok && strings.HasPrefix(name, "--") {
			arg, value = name, inline
		}
		next := func() (string, error) {
			if value != "" {
				return value, nil
			}
			if index+1 >= len(args) {
				return "", usage
			}
			index++
			return args[index], nil
		}
		switch arg {
		case "-e", "--encrypt":
			opts.encrypt = true
		case "--extract":
			opts.extract = true
		case "--keep-going", "-k":
			opts.keepGoing = true
		case "--dest", "-d":
			dest, err := next()
			if err != nil {
				return opts, err
			}
			opts.dest = dest
		case "--preset":
			preset, err := next()
			if err != nil {
				return opts, err
			}
			if !validImportPreset(preset) {
				return opts, fmt.Errorf("unknown preset %q; use best, smallest, audio or a height such as 720p", preset)
			}
			opts.preset = strings.ToLower(preset)
		default:
			if strings.HasPrefix(arg, "-") && arg != "-" {
				return opts, fmt.Errorf("unknown import option %q\n\n%s", arg, usage)
			}
			if arg == "-" {
				return opts, errors.New("reading links from stdin is not supported; pass them as arguments")
			}
			opts.urls = append(opts.urls, arg)
		}
	}
	if len(opts.urls) == 0 {
		return opts, usage
	}
	if len(opts.urls) > importCLIMaxURLs {
		return opts, fmt.Errorf("at most %d links per import", importCLIMaxURLs)
	}
	return opts, nil
}

func validImportPreset(preset string) bool {
	switch strings.ToLower(preset) {
	case "best", "smallest", "audio":
		return true
	}
	height, err := strconv.Atoi(strings.TrimSuffix(strings.ToLower(preset), "p"))
	return err == nil && height >= 144 && height <= 4320 && strings.HasSuffix(strings.ToLower(preset), "p")
}

// chooseImportVariant picks a variant of one media item for a preset; it
// mirrors the app's format presets.
func chooseImportVariant(media fileservice.URLImportMedia, preset string) (fileservice.URLImportVariant, bool) {
	var available []fileservice.URLImportVariant
	for _, variant := range media.Variants {
		if variant.Available {
			available = append(available, variant)
		}
	}
	if len(available) == 0 {
		return fileservice.URLImportVariant{}, false
	}
	pickBy := func(better func(a, b fileservice.URLImportVariant) bool, keep func(fileservice.URLImportVariant) bool) (fileservice.URLImportVariant, bool) {
		var chosen fileservice.URLImportVariant
		found := false
		for _, variant := range available {
			if keep != nil && !keep(variant) {
				continue
			}
			if !found || better(variant, chosen) {
				chosen, found = variant, true
			}
		}
		return chosen, found
	}
	larger := func(a, b fileservice.URLImportVariant) bool {
		if a.Height != b.Height {
			return a.Height > b.Height
		}
		return a.Bitrate > b.Bitrate
	}
	switch preset {
	case "best":
		for _, variant := range available {
			if variant.ID == media.DefaultVariant {
				return variant, true
			}
		}
		return pickBy(larger, nil)
	case "smallest":
		return pickBy(func(a, b fileservice.URLImportVariant) bool {
			if a.Size > 0 && b.Size > 0 && a.Size != b.Size {
				return a.Size < b.Size
			}
			return !larger(a, b)
		}, nil)
	case "audio":
		if variant, ok := pickBy(func(a, b fileservice.URLImportVariant) bool { return a.Bitrate > b.Bitrate }, func(v fileservice.URLImportVariant) bool { return v.AudioOnly }); ok {
			return variant, true
		}
		return fileservice.URLImportVariant{}, false
	}
	limit, _ := strconv.Atoi(strings.TrimSuffix(preset, "p"))
	if variant, ok := pickBy(larger, func(v fileservice.URLImportVariant) bool { return !v.AudioOnly && v.Height > 0 && v.Height <= limit }); ok {
		return variant, true
	}
	return chooseImportVariant(media, "smallest")
}

func runImport(args []string) error {
	results, err := importURLs(args)
	if err != nil {
		return err
	}
	failed := 0
	for _, result := range results {
		if result.OK {
			fmt.Println(terminalSafeText(result.Path))
			continue
		}
		failed++
		fmt.Fprintf(importLog, "import failed: %s: %s\n", terminalSafeText(redactImportURL(result.URL)), terminalSafeText(result.Error))
	}
	if failed > 0 {
		return &CLIError{Code: "import_failed", Message: fmt.Sprintf("%d of %d imports failed", failed, len(results))}
	}
	return nil
}

// importURLs runs every import and returns per-link results. A failure stops
// the run unless --keep-going is set.
func importURLs(args []string) ([]importResult, error) {
	opts, err := parseImportArgs(args)
	if err != nil {
		return nil, &CLIError{Code: "invalid_argument", Message: err.Error()}
	}
	// Downloads follow the user's cache and large-temporary-files folders,
	// like the app does, instead of the system cache.
	if err := loadCLICacheLocation(); err != nil {
		return nil, err
	}
	cacheDir, err := datadir.LargeTempDir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return nil, err
	}
	client, err := newDaemonClient()
	if err != nil {
		return nil, err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dest := strings.TrimSpace(opts.dest)
	if dest != "" && !strings.HasSuffix(dest, "/") {
		// Many links go into one folder, so --dest is always a folder.
		dest += "/"
	}
	results := make([]importResult, 0, len(opts.urls))
	for _, raw := range opts.urls {
		files, importErr := acquireImport(ctx, raw, cacheDir, opts.preset)
		for _, staged := range files {
			result := newImportResult(raw)
			result.Name, result.Size = staged.Name, staged.Size
			if importErr == nil {
				fmt.Fprintf(importLog, "upload %s\n", terminalSafeText(staged.Name))
				out, uploadErr := client.UploadInDrive(cliCurrentOptions().DriveID, staged.Path, dest, opts.encrypt, opts.extract && fileservice.IsArchive(staged.Name), importEventHandler())
				fmt.Fprintln(importLog)
				if uploadErr != nil {
					importErr = uploadErr
				} else {
					result.OK, result.Path = true, out.Entry.Path
				}
			}
			_ = datadir.RemoveURLImportWorkspaceFor(staged.Path)
			if !result.OK {
				result.Error = importErr.Error()
			}
			results = append(results, result)
		}
		if len(files) == 0 && importErr != nil {
			result := newImportResult(raw)
			result.Error = importErr.Error()
			results = append(results, result)
		}
		if importErr != nil && (!opts.keepGoing || ctx.Err() != nil) {
			break
		}
	}
	return results, nil
}

// acquireImport stages a direct file, cloud share link, or every media item
// of a platform page. Each staged file is renamed to its display name inside
// its private directory so the daemon uploads it under that name.
func acquireImport(ctx context.Context, raw, cacheDir, preset string) ([]fileservice.URLDownloadResult, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, fileservice.ErrURLDownloadInvalid
	}
	downloader := fileservice.NewURLDownloader()
	progress := func(received, total int64) {
		if total > 0 {
			fmt.Fprintf(importLog, "\rdownload %.1f%%", float64(received)*100/float64(total))
		} else {
			fmt.Fprintf(importLog, "\rdownload %s", humanSize(received))
		}
	}
	preflight := downloader.Resolve(ctx, raw)
	switch preflight.State {
	case fileservice.URLImportPreflightValid, fileservice.URLImportPreflightUnknownSize:
		fmt.Fprintf(importLog, "download %s\n", terminalSafeText(redactImportURL(raw)))
		staged, err := downloader.Download(ctx, raw, cacheDir, progress)
		fmt.Fprintln(importLog)
		if err != nil {
			return nil, err
		}
		return renameStagedImports([]fileservice.URLDownloadResult{staged})
	case fileservice.URLImportPreflightPlatform:
		var staged []fileservice.URLDownloadResult
		for _, media := range preflight.Media {
			variant, ok := chooseImportVariant(media, preset)
			if !ok {
				continue
			}
			fmt.Fprintf(importLog, "download %s (%s)\n", terminalSafeText(media.Name), terminalSafeText(variant.Label))
			result, err := downloader.AcquireMedia(ctx, raw, media.ID, variant.ID, cacheDir, progress, nil)
			fmt.Fprintln(importLog)
			if err != nil {
				for _, done := range staged {
					_ = datadir.RemoveURLImportWorkspaceFor(done.Path)
				}
				return nil, err
			}
			staged = append(staged, result)
		}
		if len(staged) == 0 {
			return nil, fmt.Errorf("no media on this page matches the %q preset", preset)
		}
		return renameStagedImports(staged)
	case fileservice.URLImportPreflightArchive, fileservice.URLImportPreflightPlaylist:
		return nil, errors.New("Internet Archive items and YouTube playlists list many files; import them from the app, or pass each file or video link")
	case fileservice.URLImportPreflightTooLarge:
		return nil, fileservice.ErrURLDownloadTooLarge
	case fileservice.URLImportPreflightUnsafe:
		return nil, fileservice.ErrURLDownloadBlocked
	}
	if strings.EqualFold(parsed.Hostname(), "t.me") || strings.EqualFold(parsed.Hostname(), "telegram.me") {
		return nil, errors.New("Telegram posts are copied inside Telegram; use the app's URL import for them")
	}
	if preflight.Message != "" {
		return nil, errors.New(preflight.Message)
	}
	return nil, fmt.Errorf("link is not importable (%s)", preflight.State)
}

func renameStagedImports(staged []fileservice.URLDownloadResult) ([]fileservice.URLDownloadResult, error) {
	for index := range staged {
		name := fileservice.SafeURLImportDisplayName(staged[index].Name)
		if name == "" {
			name = "download"
		}
		target := filepath.Join(filepath.Dir(staged[index].Path), name)
		if target != staged[index].Path {
			if err := os.Rename(staged[index].Path, target); err != nil {
				for _, done := range staged {
					_ = datadir.RemoveURLImportWorkspaceFor(done.Path)
				}
				return nil, err
			}
			staged[index].Path = target
		}
		staged[index].Name = name
	}
	return staged, nil
}

// newImportResult starts a result whose link is redacted, because JSON output
// must not echo signed query strings either.
func newImportResult(raw string) importResult {
	return importResult{URL: redactImportURL(raw)}
}

// redactImportURL keeps signed query strings out of terminals and logs.
func redactImportURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "(invalid link)"
	}
	if parsed.RawQuery != "" {
		parsed.RawQuery = "…"
	}
	parsed.Fragment = ""
	parsed.User = nil
	return parsed.String()
}
