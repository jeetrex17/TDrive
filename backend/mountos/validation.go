package mountos

import (
	"log/slog"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	capabilityPrefix = "http://127.0.0.1:"
	capabilityMarker = "/tdrive-"
	capabilityBytes  = 64
	maxLabelRunes    = 64
	maxLabelBytes    = 255
)

func validateConfig(config Config) (validatedConfig, error) {
	// config.Endpoint embeds the loopback capability token and must never be
	// logged; only which validation step failed is logged, never the value.
	endpoint, err := validateEndpoint(config.Endpoint)
	if err != nil {
		slog.Warn("mountos: config validation failed at endpoint")
		return validatedConfig{}, err
	}
	label, err := validateLabel(config.Label)
	if err != nil {
		slog.Warn("mountos: config validation failed at label")
		return validatedConfig{}, err
	}
	drive, err := normalizeWindowsDrive(config.WindowsDrive)
	if err != nil {
		slog.Warn("mountos: config validation failed at windows drive", "requested_drive", config.WindowsDrive)
		return validatedConfig{}, err
	}
	mode, err := normalizeMode(config.Mode)
	if err != nil {
		slog.Warn("mountos: config validation failed at mode", "requested_mode", config.Mode)
		return validatedConfig{}, err
	}
	return validatedConfig{endpoint: endpoint, label: label, drive: drive, mode: mode}, nil
}

func normalizeMode(mode Mode) (Mode, error) {
	switch mode {
	case "", ModeReadOnly:
		return ModeReadOnly, nil
	case ModeReadWrite:
		return ModeReadWrite, nil
	default:
		return "", ErrInvalidMode
	}
}

// validateEndpoint intentionally uses a narrow canonical grammar instead of a
// permissive URL parser. macOS additionally permits its one fixed persistent
// hostname. This rejects userinfo, alternate loopback spellings,
// encoded path components, queries, fragments, and scheme confusion in one
// place before any value reaches an OS command.
func validateEndpoint(value string) (string, error) {
	portText, capability, ok := endpointParts(value)
	if !ok || !validEndpointPort(portText) {
		return "", ErrInvalidEndpoint
	}
	if len(capability) != capabilityBytes+1 || capability[capabilityBytes] != '/' || !isLowerHex(capability[:capabilityBytes]) {
		return "", ErrInvalidEndpoint
	}
	return value, nil
}

// endpointParts splits a TDrive endpoint into its port and capability. It
// accepts the numeric loopback authority and, where the platform has one, the
// fixed hostname, and nothing else.
func endpointParts(value string) (portText, capability string, ok bool) {
	prefix := capabilityPrefix
	if !strings.HasPrefix(value, prefix) {
		if friendlyCapabilityPrefix == "" || !strings.HasPrefix(value, friendlyCapabilityPrefix) {
			return "", "", false
		}
		prefix = friendlyCapabilityPrefix
	}
	remainder := strings.TrimPrefix(value, prefix)
	markerIndex := strings.Index(remainder, capabilityMarker)
	if markerIndex <= 0 {
		return "", "", false
	}
	return remainder[:markerIndex], remainder[markerIndex+len(capabilityMarker):], true
}

// validEndpointPort reports whether portText is a canonical decimal port.
func validEndpointPort(portText string) bool {
	if len(portText) > 5 || portText[0] == '0' {
		return false
	}
	for _, char := range portText {
		if char < '0' || char > '9' {
			return false
		}
	}
	port, err := strconv.Atoi(portText)
	return err == nil && port >= 1 && port <= 65535
}

func isLowerHex(text string) bool {
	if text == "" {
		return false
	}
	for _, char := range text {
		if !((char >= '0' && char <= '9') || (char >= 'a' && char <= 'f')) {
			return false
		}
	}
	return true
}

func validateLabel(value string) (string, error) {
	if value == "" || value != strings.TrimSpace(value) || !utf8.ValidString(value) {
		return "", ErrInvalidLabel
	}
	if len(value) > maxLabelBytes || utf8.RuneCountInString(value) > maxLabelRunes {
		return "", ErrInvalidLabel
	}
	for _, char := range value {
		if unicode.Is(unicode.C, char) {
			return "", ErrInvalidLabel
		}
	}
	return value, nil
}

func normalizeWindowsDrive(value string) (string, error) {
	if value == "" {
		return "T:", nil
	}
	if len(value) != 2 || value[1] != ':' {
		return "", ErrInvalidDrive
	}
	letter := value[0]
	if letter >= 'a' && letter <= 'z' {
		letter -= 'a' - 'A'
	}
	if letter < 'A' || letter > 'Z' {
		return "", ErrInvalidDrive
	}
	return string([]byte{letter, ':'}), nil
}
