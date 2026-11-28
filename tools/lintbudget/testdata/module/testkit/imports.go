package testkit

import (
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/std/limit"
	"github.com/victorzhuk/gohan/testkit/gohantest"

	"github.com/victorzhuk/gohan/adapter/openai" // want: denied root-stdlib-only
)

var _ = gohan.Name
var _ = limit.Name
var _ = gohantest.Name
var _ = openai.Name
