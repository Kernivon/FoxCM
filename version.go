package main

// Version is the FoxCM release version. Release builds override it through
// -ldflags "-X main.Version=..."; the value here keeps `go run .` in sync with
// the VERSION file for source checkouts.
var Version = "3.1.3"
