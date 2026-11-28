// Package y stands in for a std-internal leaf package.
package y

import (
	"github.com/victorzhuk/gohan/std"
	"github.com/victorzhuk/gohan/std/limit"

	"example.com/thirdparty/p" // want: denied std-no-adapter
)

var _ = std.Name
var _ = limit.Name
var _ = p.Name
