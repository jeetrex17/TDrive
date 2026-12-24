//go:build darwin && !ios

package mountos

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/sys/unix"

	"TDrive/backend/mountlocal"
)

type darwinDependencies struct {
	prepareHostname func(context.Context, string) error
	runner          commandRunner
	userCacheDir    func() (string, error)
	inspectMount    func(string) (darwinMountInspection, error)
}

type darwinMountInspection struct {
	mounted  bool
	readOnly bool
	source   string
}

type darwinConnector struct {
	prepareHostname func(context.Context, string) error
	mu              sync.Mutex
	owner           *ownerMarker
	runner          commandRunner
	userCacheDir    func() (string, error)
	inspectMount    func(string) (darwinMountInspection, error)
	serial          uint64
	active          map[string]darwinActive
}

type darwinActive struct {
	id       uint64
	endpoint string
	mode     Mode
}

// macOS exposes a legacy f_mntfromname[90] value for WebDAV mounts: at most
// 89 URL bytes plus the terminating NUL. TDrive's 256-bit capability makes
// the reported prefix long enough to retain more than 200 bits of identity.
const darwinLegacyMountSourceMaxBytes = 89

func newPlatformConnector() Connector {
	return newDarwinConnector(darwinDependencies{})
}

func newDarwinConnector(dependencies darwinDependencies) *darwinConnector {
	runner := dependencies.runner
	if runner == nil {
		runner = execCommandRunner{}
	}
	userCacheDir := dependencies.userCacheDir
	if userCacheDir == nil {
		userCacheDir = os.UserCacheDir
	}
	inspectMount := dependencies.inspectMount
	if inspectMount == nil {
		inspectMount = inspectDarwinMount
	}
	prepareHostname := dependencies.prepareHostname
	if prepareHostname == nil {
		prepareHostname = mountlocal.Prepare
	}
	return &darwinConnector{
		prepareHostname: prepareHostname,
		owner:           &ownerMarker{},
		runner:          runner,
		userCacheDir:    userCacheDir,
		inspectMount:    inspectMount,
		active:          make(map[string]darwinActive),
	}
}

func (c *darwinConnector) Attach(parent context.Context, config Config) (Attachment, error) {
	if parent == nil {
		return Attachment{}, ErrInvalidContext
	}
	validated, err := validateConfig(config)
	if err != nil {
		return Attachment{}, err
	}
	// Administrator authorization gets its own bounded setup period; the mount's
	// 30-second deadline starts only once setup and route verification finish.
	if strings.HasPrefix(validated.endpoint, friendlyCapabilityPrefix) {
		if err := c.prepareHostname(parent, validated.endpoint); err != nil {
			return Attachment{}, err
		}
	}
	ctx, cancel, err := boundedContext(parent, attachTimeout)
	if err != nil {
		return Attachment{}, err
	}
	defer cancel()
	if err := ctx.Err(); err != nil {
		return Attachment{}, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	target, err := c.createMountpoint(ctx)
	if err != nil {
		return Attachment{}, ErrAttachFailed
	}
	succeeded := false
	defer func() {
		if !succeeded {
			c.rollback(parent, target, validated.endpoint)
		}
	}()

	// Never log validated.endpoint/config.Endpoint or inspection.source: the
	// endpoint is a loopback URL carrying this mount's bearer capability.
	slog.Debug("mountos: darwin attaching", "label", validated.label, "mode", validated.mode, "target", target)
	if err := c.runner.Run(ctx, darwinAttachPlan(validated.endpoint, validated.label, target, validated.mode)); err != nil {
		slog.Warn("mountos: darwin mount_webdav failed", "target", target, "error", err)
		return Attachment{}, ErrAttachFailed
	}
	inspection, err := c.inspectMount(target)
	if err != nil || !inspection.mounted || !darwinModeMatchesInspection(validated.mode, inspection) || !darwinSourceMatchesEndpoint(inspection.source, validated.endpoint) {
		slog.Warn("mountos: darwin attach verification failed", "target", target, "error", err)
		return Attachment{}, ErrVerificationFailed
	}

	id := c.nextID()
	c.active[target] = darwinActive{id: id, endpoint: validated.endpoint, mode: validated.mode}
	succeeded = true
	slog.Info("mountos: darwin attached", "target", target, "mode", validated.mode)
	return Attachment{
		owner:    c.owner,
		id:       id,
		kind:     KindDarwin,
		location: target,
	}, nil
}

func (c *darwinConnector) Detach(parent context.Context, attachment Attachment) error {
	ctx, cancel, err := boundedContext(parent, detachTimeout)
	if err != nil {
		return err
	}
	defer cancel()

	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.owns(attachment) {
		return ErrInvalidAttachment
	}

	active := c.active[attachment.location]
	inspection, err := c.inspectMount(attachment.location)
	if err != nil {
		return ErrVerificationFailed
	}
	if inspection.mounted && (!darwinModeMatchesInspection(active.mode, inspection) || !darwinSourceMatchesEndpoint(inspection.source, active.endpoint)) {
		return ErrAttachmentChanged
	}
	if inspection.mounted {
		if err := c.runner.Run(ctx, darwinDetachPlan(attachment.location)); err != nil {
			slog.Warn("mountos: darwin diskutil unmount failed", "target", attachment.location, "error", err)
			return ErrDetachFailed
		}
		inspection, err = c.inspectMount(attachment.location)
		if err != nil || inspection.mounted {
			return ErrVerificationFailed
		}
	}
	if err := removeEmptyDirectory(attachment.location); err != nil {
		return ErrDetachFailed
	}
	delete(c.active, attachment.location)
	slog.Info("mountos: darwin detached", "target", attachment.location)
	return nil
}

func (c *darwinConnector) Open(parent context.Context, attachment Attachment) error {
	ctx, cancel, err := boundedContext(parent, openTimeout)
	if err != nil {
		return err
	}
	defer cancel()

	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.owns(attachment) {
		return ErrInvalidAttachment
	}
	active := c.active[attachment.location]
	inspection, err := c.inspectMount(attachment.location)
	if err != nil {
		return ErrVerificationFailed
	}
	if !inspection.mounted || !darwinModeMatchesInspection(active.mode, inspection) || !darwinSourceMatchesEndpoint(inspection.source, active.endpoint) {
		return ErrAttachmentChanged
	}
	if err := c.runner.Run(ctx, darwinOpenPlan(attachment.location)); err != nil {
		return ErrOpenFailed
	}
	return nil
}

func darwinModeMatchesInspection(mode Mode, inspection darwinMountInspection) bool {
	if mode == ModeReadWrite {
		return !inspection.readOnly
	}
	return inspection.readOnly
}

func (c *darwinConnector) owns(attachment Attachment) bool {
	if attachment.owner != c.owner || attachment.kind != KindDarwin || attachment.location == "" {
		return false
	}
	active, exists := c.active[attachment.location]
	return exists && attachment.id != 0 && active.id == attachment.id
}

func (c *darwinConnector) nextID() uint64 {
	c.serial++
	if c.serial == 0 {
		c.serial++
	}
	return c.serial
}

// stableMountpointName is the mount directory single-drive sessions reuse.
const stableMountpointName = "TDrive"

// Reasons the stable mountpoint cannot be used. They only explain a fallback
// in the log, so they carry neither a path nor a mount source.
var (
	errMountpointInUse    = errors.New("in use by an attachment of this process")
	errMountpointNotPlain = errors.New("not a plain directory")
	errMountpointForeign  = errors.New("another volume is mounted there")
	errMountpointStale    = errors.New("the earlier TDrive mount did not unmount")
	errMountpointHasFiles = errors.New("it holds files")
)

// stableMountpoint returns the fixed mount directory used by single-drive
// sessions, or an error naming why it cannot be used. Keeping the path stable
// makes Finder sidebar entries, bookmarks and open windows survive remounts.
// A stale TDrive mount left by an earlier process is detached first (the
// process lock guarantees no other backend owns it), and files Finder writes
// on its own may stay.
func (c *darwinConnector) stableMountpoint(ctx context.Context, mountsDir string) (string, error) {
	target := filepath.Join(mountsDir, stableMountpointName)
	if _, taken := c.active[target]; taken {
		return "", errMountpointInUse
	}
	info, err := os.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.Mkdir(target, 0o700); err != nil {
			return "", err
		}
		return target, nil
	}
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errMountpointNotPlain
	}
	inspection, err := c.inspectMount(target)
	if err != nil {
		return "", err
	}
	if inspection.mounted {
		// The source belongs to an earlier process and carries that process's
		// capability, so it cannot be compared with the endpoint about to be
		// mounted. Only a mount that has TDrive's shape is cleared.
		if !darwinSourceIsTDriveMount(inspection.source) {
			return "", errMountpointForeign
		}
		if err := c.runner.Run(ctx, darwinDetachPlan(target)); err != nil {
			return "", err
		}
		after, err := c.inspectMount(target)
		if err != nil {
			return "", err
		}
		if after.mounted {
			return "", errMountpointStale
		}
	}
	state, err := inspectMountDirectory(target)
	if err != nil {
		return "", err
	}
	if state == mountDirectoryHasFiles {
		return "", errMountpointHasFiles
	}
	return target, nil
}

func (c *darwinConnector) createMountpoint(ctx context.Context) (string, error) {
	cacheDir, err := c.userCacheDir()
	if err != nil || !filepath.IsAbs(cacheDir) {
		return "", ErrAttachFailed
	}
	appDir := filepath.Join(cacheDir, "TDrive")
	if err := ensurePrivateDirectory(appDir); err != nil {
		return "", err
	}
	mountsDir := filepath.Join(appDir, "mounts")
	if err := ensurePrivateDirectory(mountsDir); err != nil {
		return "", err
	}
	target, stableErr := c.stableMountpoint(ctx, mountsDir)
	if stableErr != nil {
		if errors.Is(stableErr, errMountpointInUse) {
			slog.Debug("mountos: darwin stable mountpoint is taken", "reason", stableErr)
		} else {
			slog.Warn("mountos: darwin stable mountpoint unavailable", "reason", stableErr)
		}
		// Nothing of the user's is removed to keep the fixed path; a directory
		// that cannot be used falls back to the historical unique path.
		target, err = os.MkdirTemp(mountsDir, "mount-")
		if err != nil {
			return "", err
		}
	}
	if err := os.Chmod(target, 0o700); err != nil {
		_ = os.Remove(target)
		return "", err
	}
	info, err := os.Lstat(target)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0o700 {
		_ = os.Remove(target)
		return "", ErrAttachFailed
	}
	// The unique path is new and empty. The stable one may hold files Finder
	// wrote, which stay; anything else there is not ours to remove.
	state, err := inspectMountDirectory(target)
	if err != nil || state == mountDirectoryHasFiles {
		_ = os.Remove(target)
		return "", ErrAttachFailed
	}
	return target, nil
}

func (c *darwinConnector) rollback(parent context.Context, target, expectedEndpoint string) {
	inspection, err := c.inspectMount(target)
	if err != nil {
		return
	}
	if !inspection.mounted {
		_ = removeEmptyDirectory(target)
		return
	}
	if !darwinSourceMatchesEndpoint(inspection.source, expectedEndpoint) {
		return
	}
	cleanupParent := context.Background()
	if parent != nil {
		cleanupParent = context.WithoutCancel(parent)
	}
	ctx, cancel := context.WithTimeout(cleanupParent, detachTimeout)
	defer cancel()
	_ = c.runner.Run(ctx, darwinDetachPlan(target))
	_ = removeEmptyDirectory(target)
}

func ensurePrivateDirectory(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return ErrAttachFailed
	}
	return os.Chmod(path, 0o700)
}

// removeEmptyDirectory removes a mountpoint that holds nothing. Files Finder
// wrote into it are left with the directory, which the next mount reuses, and
// anything else fails the removal: it is not ours to delete.
func removeEmptyDirectory(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return ErrDetachFailed
	}
	switch state, err := inspectMountDirectory(path); {
	case err != nil, state == mountDirectoryHasFiles:
		return ErrDetachFailed
	case state == mountDirectoryEmpty:
		return os.Remove(path)
	default:
		return nil
	}
}

// mountDirectoryState describes what a mount directory holds.
type mountDirectoryState int

const (
	mountDirectoryEmpty mountDirectoryState = iota
	mountDirectoryFinderFiles
	mountDirectoryHasFiles
)

// inspectMountDirectory reports what a mount directory holds. Finder writes
// its view settings and AppleDouble sidecars into the directory behind a
// volume whenever it shows that directory unmounted. Those files alone do not
// make the directory unusable, and nothing is deleted because of them.
func inspectMountDirectory(path string) (mountDirectoryState, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return mountDirectoryHasFiles, err
	}
	state := mountDirectoryEmpty
	for _, entry := range entries {
		if !isFinderMetadata(entry.Name()) {
			return mountDirectoryHasFiles, nil
		}
		state = mountDirectoryFinderFiles
	}
	return state, nil
}

// isFinderMetadata names the files Finder writes on its own: .DS_Store holds
// the view settings of the folder and "._<name>" the attributes of <name>.
func isFinderMetadata(name string) bool {
	return name == ".DS_Store" || strings.HasPrefix(name, "._")
}

func inspectDarwinMount(target string) (darwinMountInspection, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(target, &stat); err != nil {
		return darwinMountInspection{}, err
	}
	mountpoint := nulTerminatedString(stat.Mntonname[:])
	filesystem := nulTerminatedString(stat.Fstypename[:])
	if filepath.Clean(mountpoint) != filepath.Clean(target) || filesystem != "webdav" {
		return darwinMountInspection{}, nil
	}
	return darwinMountInspection{
		mounted:  true,
		readOnly: stat.Flags&unix.MNT_RDONLY != 0,
		source:   nulTerminatedString(stat.Mntfromname[:]),
	}, nil
}

func darwinSourceMatchesEndpoint(source, endpoint string) bool {
	reported := strings.TrimSuffix(source, "/")
	expected := strings.TrimSuffix(endpoint, "/")
	if reported == expected {
		return true
	}
	return len(source) == darwinLegacyMountSourceMaxBytes &&
		len(endpoint) > len(source) &&
		strings.HasPrefix(endpoint, source)
}

// darwinSourceIsTDriveMount reports whether a kernel-reported mount source
// has the shape of a TDrive endpoint. macOS cuts the reported source to 89
// bytes, so the capability is a prefix of the real one: the loopback
// authority, the capability marker and lowercase hex are what tell a stale
// TDrive mount from any other volume at the stable path.
func darwinSourceIsTDriveMount(source string) bool {
	portText, capability, ok := endpointParts(source)
	if !ok || !validEndpointPort(portText) {
		return false
	}
	capability = strings.TrimSuffix(capability, "/")
	return len(capability) <= capabilityBytes && isLowerHex(capability)
}

func nulTerminatedString(value []byte) string {
	for index, char := range value {
		if char == 0 {
			return string(value[:index])
		}
	}
	return string(value)
}
