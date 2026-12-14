package projection

import (
	"strings"
	"testing"
)

func TestPortableFolderNameAppendsSuffixWithoutSplittingExtension(t *testing.T) {
	cases := []struct {
		name    string
		ordinal int
		want    string
	}{
		{name: "Photos", ordinal: 0, want: "Photos"},
		{name: "Photos", ordinal: 1, want: "Photos"},
		{name: "Photos", ordinal: 2, want: "Photos (2)"},
		{name: "Archive.2024", ordinal: 3, want: "Archive.2024 (3)"},
		{name: "a/b", ordinal: 1, want: "a_b"},
		{name: "Docs. ", ordinal: 2, want: "Docs (2)"},
		{name: "", ordinal: 2, want: "_ (2)"},
		{name: "CON", ordinal: 1, want: "_CON"},
	}
	for _, tc := range cases {
		got := PortableFolderName(tc.name, tc.ordinal)
		if got != tc.want {
			t.Errorf("PortableFolderName(%q, %d) = %q, want %q", tc.name, tc.ordinal, got, tc.want)
		}
		if _, err := CanonicalNameKey(got); err != nil {
			t.Errorf("PortableFolderName(%q, %d) = %q is not portable: %v", tc.name, tc.ordinal, got, err)
		}
	}
	if got := PortableFileName("Archive.2024", 3); got == PortableFolderName("Archive.2024", 3) {
		t.Fatalf("file and folder names should differ for dotted names, both %q", got)
	}
}

func TestPortableFolderNameKeepsSuffixWithinLimit(t *testing.T) {
	got := PortableFolderName(strings.Repeat("x", 300), 12)
	if len(got) != maxPortableNameBytes || !strings.HasSuffix(got, " (12)") {
		t.Fatalf("PortableFolderName long = %q (%d bytes)", got, len(got))
	}
	if _, err := CanonicalNameKey(got); err != nil {
		t.Fatalf("long folder name is not portable: %v", err)
	}
}
