// Package packaging holds the files of the packages that the program needs too.
package packaging

import _ "embed"

// Icon is the icon of the window, a PNG of 128 by 128.
//
//go:embed icons/128.png
var Icon []byte
