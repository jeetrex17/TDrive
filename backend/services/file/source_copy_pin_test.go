package file

import "testing"

func TestSourceCopyNeedsBodyPreparationRepinsAcceptedTransformedUploads(t *testing.T) {
	pinned := []sourceCopyPart{{DocumentID: 11, Size: 4, BodyID: 101}, {DocumentID: 12, Size: 4, BodyID: 102}}
	unpinned := []sourceCopyPart{{Size: 4, BodyID: 101}, {Size: 4, BodyID: 102}}
	partlyPinned := []sourceCopyPart{{DocumentID: 11, Size: 4, BodyID: 101}, {Size: 4, BodyID: 102}}
	missingBody := []sourceCopyPart{{DocumentID: 11, Size: 4, BodyID: 101}, {Size: 4}}

	tests := []struct {
		name      string
		transform string
		parts     []sourceCopyPart
		want      bool
	}{
		{name: "nothing recorded", transform: SourceCopyEncrypt, want: true},
		{name: "a body is still missing", transform: SourceCopyEncrypt, parts: missingBody, want: true},
		{name: "encrypted upload accepted but not pinned", transform: SourceCopyEncrypt, parts: unpinned, want: true},
		{name: "decrypted upload accepted but not pinned", transform: SourceCopyDecrypt, parts: unpinned, want: true},
		{name: "transformed upload partly pinned", transform: SourceCopyDecrypt, parts: partlyPinned, want: true},
		{name: "transformed upload pinned", transform: SourceCopyEncrypt, parts: pinned, want: false},
		{name: "kept bodies are pinned when sent", transform: SourceCopyKeep, parts: pinned, want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			job := sourceCopyJob{Transform: test.transform, Parts: test.parts}
			if got := job.needsBodyPreparation(); got != test.want {
				t.Fatalf("needsBodyPreparation() = %t, want %t", got, test.want)
			}
		})
	}
}
