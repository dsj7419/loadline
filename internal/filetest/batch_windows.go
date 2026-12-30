package filetest

import "path/filepath"

// FromBatch returns the name by which the batch file at batch reaches the file
// at path, from its own folder. cmd.exe reads a batch file in the console's
// code page, where a letter beyond ASCII in a path, as in the temporary folder
// of a user with such a name, is another one. From another drive only the path
// itself leads to the file.
func FromBatch(batch, path string) string {
	fromFolder, err := filepath.Rel(filepath.Dir(batch), path)
	if err != nil {
		return path
	}
	return `%~dp0` + fromFolder
}
