package markers

// DockerfileAtRoot returns the Dockerfile at dockerfilePath ("" means
// "Dockerfile") under the archive's source root, or "" when it is missing,
// a link, or larger than 64 KiB. The build guest still reads the file itself;
// this copy only tells the builder what the file declares.
func DockerfileAtRoot(path, sourceRoot, dockerfilePath string) string {
	if dockerfilePath == "" {
		dockerfilePath = "Dockerfile"
	}
	return readTarballFileAtRoot(path, dockerfilePath, sourceRoot)
}
