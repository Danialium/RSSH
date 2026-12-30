The Windows release build script copies the portable payload ZIP into this
directory before compiling the installer. This placeholder keeps go:embed valid
when building the repository without packaging.
