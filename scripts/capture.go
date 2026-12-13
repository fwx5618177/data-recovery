// Package scripts embeds the same reviewed Windows helper that is shipped
// for standalone use. Never look up a script in the user's working directory.
package scripts

import _ "embed"

//go:embed capture-disk-window.ps1
var Capture string
