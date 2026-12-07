package repofacts

import "path/filepath"

func detectDeno(files []string, root string) *LanguageFacts {
	var modules []ModuleFacts
	lock := false
	for _, p := range files {
		switch filepath.Base(p) {
		case "deno.json", "deno.jsonc":
			modules = append(modules, ModuleFacts{
				Path:     rel(root, filepath.Dir(p)),
				Manifest: filepath.Base(p),
			})
		case "deno.lock":
			lock = true
		}
	}
	if len(modules) == 0 {
		return nil
	}
	return &LanguageFacts{
		Lang:             "deno",
		Modules:          modules,
		PackageManager:   "deno",
		ToolchainVersion: "latest",
		HasLockfile:      lock,
	}
}

func nodePackageManager(f *RepoFacts) string {
	for _, l := range f.Languages {
		if l.Lang == "node" {
			return l.PackageManager
		}
	}
	return ""
}
