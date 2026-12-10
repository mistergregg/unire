package preview

// testCat is a catalog of made-up recipes: Unire has none of its own, so its tests use neutral ones.
var testCat = NewCatalog([]Recipe{
	{Name: "alpha", Label: "Alpha", Command: []string{"alpha-serve", "--port", "8080"}, Port: 8080,
		Ready: Ready{HTTPPath: "/"}, Priority: 20, Detect: DetectRules{Files: []string{"alpha.manifest"}}},
	{Name: "beta", Command: []string{"sh", "-c", "beta-serve", "preview"}, Port: 8080, Ready: Ready{HTTPPath: "/"},
		Priority: 10, HostHeader: "localhost", Hint: "a line under the app",
		Detect: DetectRules{Files: []string{"beta.json"}, SkipDirs: []string{"skipme"}, Contains: []Contain{
			{File: "beta.json", Matches: `"run"\s*:`}, {File: "beta.json", Matches: `"toolkit"\s*:`}}}},
	{Name: "plain", Command: []string{"plain-serve"}, Port: 8080, Ready: Ready{HTTPPath: "/"},
		Detect: DetectRules{Files: []string{"index.html"}, SkipDirs: []string{"skipme", "output"}}},
})
