// Package deviceenv parses User-Agent strings and sanitizes client environment telemetry
// without external dependencies.
package deviceenv

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
)

const (
	MaxOSNameLen         = 32
	MaxOSVersionLen      = 32
	MaxBrowserNameLen    = 32
	MaxBrowserVersionLen = 32
	MaxDeviceModelLen    = 64
	MaxSDKVersionLen     = 32
	MaxUserAgentLen      = 512
	MaxEnvMetaKeys       = 32
	MaxEnvMetaKeyLen     = 64
	MaxEnvMetaValueLen   = 256
	MaxEnvMetaJSONBytes  = 4096
)

// Info captures structured and raw client environment metadata reported by SDKs.
type Info struct {
	OSName         string
	OSVersion      string
	BrowserName    string
	BrowserVersion string
	DeviceModel    string
	SDKVersion     string
	UserAgent      string
	EnvMeta        map[string]string
}

var (
	reNativeIOS     = regexp.MustCompile(`NeoPush-iOS/[^\s]+\s*\(([^;)]+);\s*(iOS|iPadOS|macOS|tvOS|watchOS)\s+([^;)]+)\)`)
	reNativeAndroid = regexp.MustCompile(`NeoPush-Android/[^\s]+\s*\(([^;)]+);\s*Android\s+([^;)]+)\)`)
	reIPadOS        = regexp.MustCompile(`iPad.*?(?:CPU OS|OS)\s+([0-9_]+)`)
	reIOS           = regexp.MustCompile(`(?:iPhone|iPod).*?(?:CPU iPhone OS|CPU OS|OS)\s+([0-9_]+)`)
	reAndroid       = regexp.MustCompile(`Android\s+([0-9][0-9.]*)`)
	reAndroidModel  = regexp.MustCompile(`Android\s+[0-9][0-9.]*;\s*(?:[a-z]{2}(?:[-_][A-Za-z]{2})?;\s*)?([^;)]+?)(?:\s+Build/[^;)]+)?(?:\)|;)`)
	reMacOS         = regexp.MustCompile(`Mac OS X\s+([0-9_]+)`)
	reWindowsNT     = regexp.MustCompile(`Windows NT\s+([0-9.]+)`)
	reCrOS          = regexp.MustCompile(`CrOS\s+\S+\s+([0-9.]+)`)

	browserPatterns = []struct {
		name string
		re   *regexp.Regexp
	}{
		{"Edge", regexp.MustCompile(`(?:Edg|EdgiOS|EdgA)/([0-9.]+)`)},
		{"Opera", regexp.MustCompile(`(?:OPR|Opera)/([0-9.]+)`)},
		{"Samsung Internet", regexp.MustCompile(`SamsungBrowser/([0-9.]+)`)},
		{"Firefox", regexp.MustCompile(`(?:Firefox|FxiOS)/([0-9.]+)`)},
		{"Chrome", regexp.MustCompile(`(?:Chrome|CriOS)/([0-9.]+)`)},
	}
	reSafariVersion = regexp.MustCompile(`Version/([0-9.]+).*Safari/`)
)

// ParseUserAgent extracts OS, browser, and device model fields from a User-Agent string.
func ParseUserAgent(ua string) Info {
	ua = truncateRunes(ua, MaxUserAgentLen)
	if ua == "" {
		return Info{}
	}
	var out Info
	out.UserAgent = ua

	// Native NeoPush SDK User-Agent formats take precedence.
	if m := reNativeIOS.FindStringSubmatch(ua); m != nil {
		out.DeviceModel = truncateRunes(m[1], MaxDeviceModelLen)
		out.OSName = truncateRunes(m[2], MaxOSNameLen)
		out.OSVersion = truncateRunes(strings.ReplaceAll(m[3], "_", "."), MaxOSVersionLen)
		return out
	}
	if m := reNativeAndroid.FindStringSubmatch(ua); m != nil {
		out.DeviceModel = truncateRunes(m[1], MaxDeviceModelLen)
		out.OSName = "Android"
		out.OSVersion = truncateRunes(m[2], MaxOSVersionLen)
		return out
	}

	// OS & device model detection.
	switch {
	case strings.Contains(ua, "iPad"):
		out.OSName = "iPadOS"
		if m := reIPadOS.FindStringSubmatch(ua); m != nil {
			out.OSVersion = strings.ReplaceAll(m[1], "_", ".")
		}
		out.DeviceModel = "iPad"
	case strings.Contains(ua, "iPhone") || strings.Contains(ua, "iPod"):
		out.OSName = "iOS"
		if m := reIOS.FindStringSubmatch(ua); m != nil {
			out.OSVersion = strings.ReplaceAll(m[1], "_", ".")
		}
		if strings.Contains(ua, "iPhone") {
			out.DeviceModel = "iPhone"
		} else {
			out.DeviceModel = "iPod"
		}
	case strings.Contains(ua, "Android"):
		out.OSName = "Android"
		if m := reAndroid.FindStringSubmatch(ua); m != nil {
			out.OSVersion = m[1]
		}
		if m := reAndroidModel.FindStringSubmatch(ua); m != nil {
			model := strings.TrimSpace(m[1])
			if model != "" && model != "K" && !strings.EqualFold(model, "wv") {
				out.DeviceModel = model
			}
		}
	case strings.Contains(ua, "CrOS"):
		out.OSName = "ChromeOS"
		if m := reCrOS.FindStringSubmatch(ua); m != nil {
			out.OSVersion = m[1]
		}
	case strings.Contains(ua, "Mac OS X"):
		out.OSName = "macOS"
		if m := reMacOS.FindStringSubmatch(ua); m != nil {
			out.OSVersion = strings.ReplaceAll(m[1], "_", ".")
		}
	case strings.Contains(ua, "Windows NT"):
		out.OSName = "Windows"
		if m := reWindowsNT.FindStringSubmatch(ua); m != nil {
			switch m[1] {
			case "10.0":
				out.OSVersion = "10/11"
			case "6.3":
				out.OSVersion = "8.1"
			case "6.2":
				out.OSVersion = "8"
			case "6.1":
				out.OSVersion = "7"
			default:
				out.OSVersion = m[1]
			}
		}
	case strings.Contains(ua, "Linux"):
		out.OSName = "Linux"
	}

	// Browser detection (Edge/Opera/Samsung/Firefox before Chrome; Chrome before Safari).
	for _, bp := range browserPatterns {
		if m := bp.re.FindStringSubmatch(ua); m != nil {
			out.BrowserName = bp.name
			out.BrowserVersion = m[1]
			break
		}
	}
	if out.BrowserName == "" {
		if m := reSafariVersion.FindStringSubmatch(ua); m != nil {
			out.BrowserName = "Safari"
			out.BrowserVersion = m[1]
		}
	}

	out.OSName = truncateRunes(out.OSName, MaxOSNameLen)
	out.OSVersion = truncateRunes(out.OSVersion, MaxOSVersionLen)
	out.BrowserName = truncateRunes(out.BrowserName, MaxBrowserNameLen)
	out.BrowserVersion = truncateRunes(out.BrowserVersion, MaxBrowserVersionLen)
	out.DeviceModel = truncateRunes(out.DeviceModel, MaxDeviceModelLen)
	return out
}

// EnrichAndSanitize preserves explicit SDK-supplied fields, backfills missing values from UserAgent,
// and enforces length and EnvMeta size limits.
func EnrichAndSanitize(in Info) Info {
	out := Info{
		OSName:         strings.TrimSpace(in.OSName),
		OSVersion:      strings.TrimSpace(in.OSVersion),
		BrowserName:    strings.TrimSpace(in.BrowserName),
		BrowserVersion: strings.TrimSpace(in.BrowserVersion),
		DeviceModel:    strings.TrimSpace(in.DeviceModel),
		SDKVersion:     strings.TrimSpace(in.SDKVersion),
		UserAgent:      truncateRunes(in.UserAgent, MaxUserAgentLen),
	}

	if out.UserAgent != "" {
		parsed := ParseUserAgent(out.UserAgent)
		if out.OSName == "" {
			out.OSName = parsed.OSName
		}
		if out.OSVersion == "" {
			out.OSVersion = parsed.OSVersion
		}
		if out.BrowserName == "" {
			out.BrowserName = parsed.BrowserName
		}
		if out.BrowserVersion == "" {
			out.BrowserVersion = parsed.BrowserVersion
		}
		if out.DeviceModel == "" {
			out.DeviceModel = parsed.DeviceModel
		}
	}

	out.OSName = truncateRunes(out.OSName, MaxOSNameLen)
	out.OSVersion = truncateRunes(out.OSVersion, MaxOSVersionLen)
	out.BrowserName = truncateRunes(out.BrowserName, MaxBrowserNameLen)
	out.BrowserVersion = truncateRunes(out.BrowserVersion, MaxBrowserVersionLen)
	out.DeviceModel = truncateRunes(out.DeviceModel, MaxDeviceModelLen)
	out.SDKVersion = truncateRunes(out.SDKVersion, MaxSDKVersionLen)
	out.EnvMeta = sanitizeEnvMeta(in.EnvMeta)
	return out
}

func sanitizeEnvMeta(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	keys := slices.Sorted(maps.Keys(in))
	out := make(map[string]string, min(len(keys), MaxEnvMetaKeys))
	for _, rawKey := range keys {
		if len(out) >= MaxEnvMetaKeys {
			break
		}
		k := truncateRunes(rawKey, MaxEnvMetaKeyLen)
		if k == "" {
			continue
		}
		v := truncateRunes(in[rawKey], MaxEnvMetaValueLen)
		out[k] = v
		if enc, err := json.Marshal(out); err != nil || len(enc) > MaxEnvMetaJSONBytes {
			delete(out, k)
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// MarshalEnvMeta encodes sanitized env metadata to JSON, returning nil if empty.
func MarshalEnvMeta(m map[string]string) json.RawMessage {
	san := sanitizeEnvMeta(m)
	if len(san) == 0 {
		return nil
	}
	b, err := json.Marshal(san)
	if err != nil {
		return nil
	}
	return b
}

// ParseEnvMetaJSON decodes a JSON object into a string map, returning nil on empty/invalid input.
func ParseEnvMetaJSON(raw json.RawMessage) map[string]string {
	if len(raw) == 0 {
		return nil
	}
	var m map[string]string
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil
	}
	return sanitizeEnvMeta(m)
}

func truncateRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes])
}
