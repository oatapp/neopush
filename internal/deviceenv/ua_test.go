package deviceenv

import (
	"fmt"
	"strings"
	"testing"
)

func TestParseUserAgent(t *testing.T) {
	tests := []struct {
		name string
		ua   string
		want Info
	}{
		{
			name: "chrome on macOS",
			ua:   "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.6778.109 Safari/537.36",
			want: Info{OSName: "macOS", OSVersion: "10.15.7", BrowserName: "Chrome", BrowserVersion: "131.0.6778.109"},
		},
		{
			name: "safari on iPhone iOS",
			ua:   "Mozilla/5.0 (iPhone; CPU iPhone OS 18_2 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.2 Mobile/15E148 Safari/604.1",
			want: Info{OSName: "iOS", OSVersion: "18.2", BrowserName: "Safari", BrowserVersion: "18.2", DeviceModel: "iPhone"},
		},
		{
			name: "safari on iPad",
			ua:   "Mozilla/5.0 (iPad; CPU OS 17_6 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.6 Mobile/15E148 Safari/604.1",
			want: Info{OSName: "iPadOS", OSVersion: "17.6", BrowserName: "Safari", BrowserVersion: "17.6", DeviceModel: "iPad"},
		},
		{
			name: "edge on windows",
			ua:   "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.2903.86",
			want: Info{OSName: "Windows", OSVersion: "10/11", BrowserName: "Edge", BrowserVersion: "131.0.2903.86"},
		},
		{
			name: "firefox on linux",
			ua:   "Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0",
			want: Info{OSName: "Linux", BrowserName: "Firefox", BrowserVersion: "133.0"},
		},
		{
			name: "android chrome with model",
			ua:   "Mozilla/5.0 (Linux; Android 14; Pixel 8 Pro Build/AP2A.240805.005) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.6778.81 Mobile Safari/537.36",
			want: Info{OSName: "Android", OSVersion: "14", BrowserName: "Chrome", BrowserVersion: "131.0.6778.81", DeviceModel: "Pixel 8 Pro"},
		},
		{
			name: "opera on windows",
			ua:   "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36 OPR/114.0.0.0",
			want: Info{OSName: "Windows", OSVersion: "10/11", BrowserName: "Opera", BrowserVersion: "114.0.0.0"},
		},
		{
			name: "samsung internet on android",
			ua:   "Mozilla/5.0 (Linux; Android 14; SM-S928B) AppleWebKit/537.36 (KHTML, like Gecko) SamsungBrowser/27.0 Chrome/125.0.0.0 Mobile Safari/537.36",
			want: Info{OSName: "Android", OSVersion: "14", BrowserName: "Samsung Internet", BrowserVersion: "27.0", DeviceModel: "SM-S928B"},
		},
		{
			name: "native neopush iOS",
			ua:   "NeoPush-iOS/1.1.0 (iPhone16,2; iOS 18.2)",
			want: Info{OSName: "iOS", OSVersion: "18.2", DeviceModel: "iPhone16,2"},
		},
		{
			name: "native neopush android",
			ua:   "NeoPush-Android/1.1.0 (Google Pixel 9; Android 15)",
			want: Info{OSName: "Android", OSVersion: "15", DeviceModel: "Google Pixel 9"},
		},
		{
			name: "empty ua",
			ua:   "   ",
			want: Info{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseUserAgent(tc.ua)
			if got.OSName != tc.want.OSName ||
				got.OSVersion != tc.want.OSVersion ||
				got.BrowserName != tc.want.BrowserName ||
				got.BrowserVersion != tc.want.BrowserVersion ||
				got.DeviceModel != tc.want.DeviceModel {
				t.Fatalf("ParseUserAgent(%q) = %+v, want %+v", tc.ua, got, tc.want)
			}
		})
	}
}

func TestEnrichAndSanitize(t *testing.T) {
	// Explicit fields win over UA fallback.
	got := EnrichAndSanitize(Info{
		OSName:    "macOS",
		OSVersion: "15.2",
		UserAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36",
		EnvMeta:   map[string]string{"screen": "1440x900", "": "drop"},
	})
	if got.OSName != "macOS" || got.OSVersion != "15.2" {
		t.Fatalf("explicit OS overwritten: %+v", got)
	}
	if got.BrowserName != "Chrome" || got.BrowserVersion != "131.0.0.0" {
		t.Fatalf("expected UA backfill for browser: %+v", got)
	}
	if _, exists := got.EnvMeta[""]; exists {
		t.Fatalf("empty env_meta key should be dropped: %+v", got.EnvMeta)
	}

	// Enforce truncation and max key bounds.
	hugeMeta := make(map[string]string)
	for i := range 50 {
		hugeMeta[fmt.Sprintf("k%02d", i)] = strings.Repeat("v", 400)
	}
	bounded := EnrichAndSanitize(Info{
		OSName:         strings.Repeat("o", 100),
		OSVersion:      strings.Repeat("1", 100),
		BrowserName:    strings.Repeat("b", 100),
		BrowserVersion: strings.Repeat("2", 100),
		DeviceModel:    strings.Repeat("m", 100),
		SDKVersion:     strings.Repeat("s", 100),
		UserAgent:      strings.Repeat("u", 800),
		EnvMeta:        hugeMeta,
	})
	if len(bounded.OSName) != MaxOSNameLen ||
		len(bounded.OSVersion) != MaxOSVersionLen ||
		len(bounded.BrowserName) != MaxBrowserNameLen ||
		len(bounded.BrowserVersion) != MaxBrowserVersionLen ||
		len(bounded.DeviceModel) != MaxDeviceModelLen ||
		len(bounded.SDKVersion) != MaxSDKVersionLen ||
		len(bounded.UserAgent) != MaxUserAgentLen {
		t.Fatalf("expected truncated fields, got lengths: os=%d/%d br=%d/%d model=%d sdk=%d ua=%d",
			len(bounded.OSName), len(bounded.OSVersion), len(bounded.BrowserName), len(bounded.BrowserVersion),
			len(bounded.DeviceModel), len(bounded.SDKVersion), len(bounded.UserAgent))
	}
	if len(bounded.EnvMeta) > MaxEnvMetaKeys {
		t.Fatalf("env_meta keys = %d > %d", len(bounded.EnvMeta), MaxEnvMetaKeys)
	}
	raw := MarshalEnvMeta(bounded.EnvMeta)
	if len(raw) > MaxEnvMetaJSONBytes {
		t.Fatalf("env_meta JSON len = %d > %d", len(raw), MaxEnvMetaJSONBytes)
	}
}
