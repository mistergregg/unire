package session

import "testing"

func TestSlug(t *testing.T) {
	cases := map[string]string{
		"Add a login page!": "add-a-login-page",
		"  ":                "task",
		"UPPER_case--x":     "upper-case-x",
		"Lets change the PR and branch creation, well more the branch": "lets-change-the-pr-and-branch-creation",
	}
	for in, want := range cases {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBranch(t *testing.T) {
	cases := []struct {
		spec Spec
		want string
	}{
		{Spec{Agent: "claude", Task: "Fix the bug"}, "fix/fix-the-bug"},
		{Spec{Agent: "claude", Task: "Add a login page"}, "feat/add-a-login-page"},
		{Spec{Agent: "claude", Task: "Update README install steps"}, "docs/update-readme-install-steps"},
		{Spec{Agent: "claude", Task: "Simplify auth middleware"}, "refactor/simplify-auth-middleware"},
		{Spec{Agent: "claude", Task: "Bump sqlite dependency"}, "chore/bump-sqlite-dependency"},
		{Spec{Agent: "claude", Task: "fix(auth): handle token expiry"}, "fix/handle-token-expiry"},
		{Spec{Agent: "claude", Label: "small-fix", Task: "Login redirect"}, "fix/login-redirect"},
		{Spec{Agent: "claude", Label: "docs", Task: "Setup guide"}, "docs/setup-guide"},
		{Spec{Agent: "claude", Task: "Anything", BranchName: "feat/custom-name"}, "feat/custom-name"},
	}
	for _, c := range cases {
		if got := c.spec.Branch(); got != c.want {
			t.Errorf("Branch(%+v) = %q, want %q", c.spec, got, c.want)
		}
	}
}

func TestParseRepoRemote(t *testing.T) {
	cases := []struct{ in, name, url, base string }{
		{"https://git.example.com/me/api.git", "api", "https://git.example.com/me/api.git", ""},
		{"https://github.com/me/web#develop", "web", "https://github.com/me/web", "develop"},
		{"git@github.com:me/shared-lib.git", "shared-lib", "git@github.com:me/shared-lib.git", ""},
	}
	for _, c := range cases {
		r, err := ParseRepo(c.in)
		if err != nil {
			t.Fatalf("%s: %v", c.in, err)
		}
		if r.Name != c.name || r.URL != c.url || r.Base != c.base || r.LocalPath != "" {
			t.Errorf("ParseRepo(%q) = %+v", c.in, r)
		}
	}
}

func TestParseRepoLocalDir(t *testing.T) {
	dir := t.TempDir()
	r, err := ParseRepo(dir + "#main")
	if err != nil {
		t.Fatal(err)
	}
	if r.LocalPath == "" || r.Base != "main" || r.URL != "/remotes/"+r.Name {
		t.Errorf("unexpected repo %+v", r)
	}
}

func TestParseRepoEmpty(t *testing.T) {
	for _, in := range []string{"", "  ", "#main"} {
		if _, err := ParseRepo(in); err == nil {
			t.Errorf("ParseRepo(%q) should fail", in)
		}
	}
}
