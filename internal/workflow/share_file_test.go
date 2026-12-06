package workflow

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/mistergregg/unire/internal/tools"
)

func TestParseSharedOfficeFile(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString([]byte("PK\x03\x04data"))
	s, ok := parseShared("report.xlsx\n" + tools.ShareFile + "\n" + b64)
	if !ok || s.Name != "report.xlsx" || s.Kind != tools.ShareFile || s.Content != b64 {
		t.Fatalf("office file not accepted: %+v %v", s, ok)
	}
	if _, ok := parseShared("run.exe\n" + tools.ShareFile + "\n" + b64); ok {
		t.Error("a file kind with a non-office extension was accepted")
	}
	if _, ok := parseShared("a.docx\n" + tools.ShareFile + "\n!!notbase64"); ok {
		t.Error("bad base64 was accepted")
	}
	big := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", tools.ShareMaxFile+1)))
	if _, ok := parseShared("big.pdf\n" + tools.ShareFile + "\n" + big); ok {
		t.Error("an oversize file was accepted")
	}
}
