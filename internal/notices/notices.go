// Package notices holds the licences of the libraries that pdf4win is made
// with. The text is made by tools/licenses (see release.sh) and is shown in
// Help > Third-party notices; the installer puts the same file next to the
// program.
package notices

import _ "embed"

//go:embed THIRD-PARTY-NOTICES.txt
var Text string
