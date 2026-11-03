// Package buildinfo holds what the build stamps into the binary.
package buildinfo

// Version is set at build time by scripts/build-deb.sh. Anything built by hand says "dev".
var Version = "dev"
