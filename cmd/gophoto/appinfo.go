package main

import (
	"os"
	"runtime/debug"
	"strings"
)

// appName is the command name used in help text, config paths and temp files.
const appName = "gophoto"

// repoURL is the project home, used in the geocoder User-Agent and help text.
const repoURL = "https://github.com/billysbar/GoPhotoSort"

// version is set at build time: go build -ldflags "-X main.version=v1.2.3".
var version = "dev"

// programVersion is the version to show. Release builds have it set; for "go
// install" it is the one Go recorded.
func programVersion() string {
	v := version
	if info, ok := debug.ReadBuildInfo(); ok && v == "dev" && info.Main.Version != "" && info.Main.Version != "(devel)" {
		v = info.Main.Version
	}
	return strings.TrimPrefix(v, "v")
}

// getenv reads the environment variable GOPHOTO_<key>.
func getenv(key string) string {
	return strings.TrimSpace(os.Getenv("GOPHOTO_" + key))
}
