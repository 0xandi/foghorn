// Command foghorn-security tells you when a technology you depend on has a
// security problem. See README.md.
package main

import "github.com/0xandi/foghorn/internal/security/app"

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() { app.Main(version, "foghorn-security") }
