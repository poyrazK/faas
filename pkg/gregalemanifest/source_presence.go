package gregalemanifest

import "io/fs"

// HasSourceManifest checks the workload root, with the selected project root
// as fallback. Only regular files can be selected by the deploy archive reader.
func HasSourceManifest(fsys fs.FS, workloadRoot string) (bool, error) {
	roots := []string{"."}
	if workloadRoot != "" && workloadRoot != "." {
		roots = []string{workloadRoot, "."}
	}
	for _, root := range roots {
		entries, err := fs.ReadDir(fsys, root)
		if err != nil {
			return false, err
		}
		for _, entry := range entries {
			switch entry.Name() {
			case "gregale.yaml", "gregale.yml", "gregale.toml":
				if entry.Type().IsRegular() {
					return true, nil
				}
			}
		}
	}
	return false, nil
}
