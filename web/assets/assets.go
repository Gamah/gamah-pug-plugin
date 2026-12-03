// Package assets carries the site's stylesheet into the binary.
package assets

import _ "embed"

//go:embed site.css
var CSS []byte
