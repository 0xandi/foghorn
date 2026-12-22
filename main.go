// Command foghorn is Foghorn Security (cmd/foghorn-security) under its first
// name, so "go install github.com/0xandi/foghorn@latest" keeps working.
package main

import "github.com/0xandi/foghorn/internal/security/app"

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() { app.Main(version, "foghorn") }
