package updater

import "runtime"

// Platform identifies the build the running process was compiled for.
type Platform struct {
	OS   string
	Arch string
}

// HostPlatform returns the platform of the running binary.
func HostPlatform() Platform {
	return Platform{OS: runtime.GOOS, Arch: runtime.GOARCH}
}

const (
	checksumsAssetName          = "checksums.txt"
	checksumsSignatureAssetName = "checksums.txt.sig"
)

// assetSuffix maps a platform to the exact release asset suffix produced by
// .github/workflows/release.yml. CLI archives share similar prefixes.
func assetSuffix(p Platform) (string, bool) {
	switch p {
	case Platform{OS: "darwin", Arch: "arm64"}:
		return "macos-arm64.zip", true
	case Platform{OS: "windows", Arch: "amd64"}:
		return "windows-amd64.zip", true
	case Platform{OS: "linux", Arch: "amd64"}:
		return "x86_64.AppImage", true
	case Platform{OS: "android", Arch: "arm64"}:
		return "android-arm64.apk", true
	}
	return "", false
}

// appAssetName returns the exact application asset name for tag on platform p.
func appAssetName(tag string, p Platform) (string, bool) {
	suffix, ok := assetSuffix(p)
	if !ok {
		return "", false
	}
	return "TDrive-" + tag + "-" + suffix, true
}

// displayOS is the user-facing name of a GOOS value.
func displayOS(os string) string {
	switch os {
	case "darwin":
		return "macOS"
	case "windows":
		return "Windows"
	case "linux":
		return "Linux"
	case "android":
		return "Android"
	}
	return os
}
