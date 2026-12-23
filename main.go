package main

import (
	"os"

	roscopecmd "github.com/naterator/roscope/cmd/roscope"
)

var (
	Version   = "dev"
	Commit    = "unknown"
	BuildDate = "unknown"
)

func main() {
	roscopecmd.SetBuildInfo(roscopecmd.BuildInfo{
		Version:   Version,
		Commit:    Commit,
		BuildDate: BuildDate,
	})
	os.Exit(roscopecmd.Execute(os.Args[1:]))
}
