package core

import (
	"errors"
	"strings"
	"testing"

	readservice "TDrive/backend/services/read"
)

func TestChildFolderIDPicksTheOnlyMatch(t *testing.T) {
	folders := []readservice.Folder{
		{ID: "d:docs", Name: "Docs"},
		{ID: "d:photos", Name: "Photos"},
	}
	got, err := childFolderID(folders, "Photos", "/Photos", "/Photos/2024")
	if err != nil {
		t.Fatalf("childFolderID: %v", err)
	}
	if got != "d:photos" {
		t.Fatalf("childFolderID = %q, want d:photos", got)
	}
}

func TestChildFolderIDRefusesDuplicateSiblings(t *testing.T) {
	folders := []readservice.Folder{
		{ID: "d:first", Name: "Photos"},
		{ID: "d:other", Name: "Docs"},
		{ID: "d:second", Name: "Photos"},
	}
	got, err := childFolderID(folders, "Photos", "/Photos", "/Photos/2024")
	if err == nil {
		t.Fatalf("childFolderID = %q, want an ambiguity error", got)
	}
	if errors.Is(err, ErrPathNotFound) {
		t.Fatalf("duplicate names reported as not found: %v", err)
	}
	if !strings.Contains(err.Error(), "ambiguous") || !strings.Contains(err.Error(), "/Photos") {
		t.Fatalf("error = %q, want it to name the ambiguous folder", err)
	}
}

func TestChildFolderIDMissingIsNotFound(t *testing.T) {
	folders := []readservice.Folder{{ID: "d:docs", Name: "Docs"}}
	if _, err := childFolderID(folders, "Photos", "/Photos", "/Photos/2024"); !errors.Is(err, ErrPathNotFound) {
		t.Fatalf("err = %v, want ErrPathNotFound", err)
	}
}

func TestChildFolderIDIsCaseSensitive(t *testing.T) {
	folders := []readservice.Folder{
		{ID: "d:upper", Name: "Photos"},
		{ID: "d:lower", Name: "photos"},
	}
	got, err := childFolderID(folders, "photos", "/photos", "/photos")
	if err != nil || got != "d:lower" {
		t.Fatalf("childFolderID = %q, %v; want d:lower, nil", got, err)
	}
}
