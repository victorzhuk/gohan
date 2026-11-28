package chains

import (
	gohan "github.com/victorzhuk/gohan/core"   // want: denied core-leaf-no-driver-or-runtime
	"github.com/victorzhuk/gohan/core/runtime" // want: denied core-leaf-no-driver-or-runtime
	"github.com/victorzhuk/gohan/core/types"
)

var _ = gohan.Name
var _ = runtime.Name
var _ = types.Name
