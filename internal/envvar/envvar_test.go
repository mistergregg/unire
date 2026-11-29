package envvar

import "testing"

func TestGetFallsBackToTheNameFromBeforeTheRename(t *testing.T) {
	t.Setenv("UNIRE_ENVTEST", "old")
	if got := Get("ENVTEST"); got != "old" {
		t.Fatalf("only UNIRE_ set: got %q, want old", got)
	}
	t.Setenv("KENNEL_ENVTEST", "new")
	if got := Get("ENVTEST"); got != "new" {
		t.Fatalf("both set: got %q, want new", got)
	}
	t.Setenv("KENNEL_ENVTEST", "")
	if got := Get("ENVTEST"); got != "" {
		t.Fatalf("KENNEL_ set to empty should win: got %q", got)
	}
}

func TestImageRenamesOnlyTheOldSandboxImages(t *testing.T) {
	for in, want := range map[string]string{
		"ghcr.io/mistergregg/unire-sandbox:latest": "ghcr.io/mistergregg/kennel-sandbox:latest",
		"ghcr.io/mistergregg/unire-sandbox":        "ghcr.io/mistergregg/kennel-sandbox",
		"unire-sandbox":                            "kennel-sandbox",
		"unire-sandbox:dev":                        "kennel-sandbox:dev",
		"localhost:5000/unire-sandbox:1":           "localhost:5000/unire-sandbox:1",
		"ghcr.io/someone/unire-sandbox:latest":     "ghcr.io/someone/unire-sandbox:latest",
		"kennel-sandbox-addons:abc":                "kennel-sandbox-addons:abc",
		"":                                         "",
	} {
		if got := Image(in); got != want {
			t.Errorf("Image(%q) = %q, want %q", in, got, want)
		}
	}
}
