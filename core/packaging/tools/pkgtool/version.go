package main

import (
	"fmt"

	"dogego/version"
)

// releaseVersion is the user-facing package version, e.g. 0.1.1-beta.
func releaseVersion() string {
	v := version.ClientVersion
	if version.Beta {
		v += "-beta"
	}
	return v
}

func runVersion(args []string) error {
	fs := newFlags("version")
	numeric := fs.Bool("numeric", false, "print only MAJOR.MINOR.PATCH (Windows file version, Info.plist)")
	_ = fs.Parse(args)
	if *numeric {
		fmt.Println(version.ClientVersion)
		return nil
	}
	fmt.Println(releaseVersion())
	return nil
}
