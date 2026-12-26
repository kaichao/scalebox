package main

import (
	"os"

	"github.com/kaichao/scalebox/pkg/module"
)

// handlers maps the task header "action" to its handler.
var handlers = map[string]module.HandlerFunc{
	"allocate": actionAllocate,
	"renew":    actionRenew,
	"release":  actionRelease,
	"slot-on":  actionSlotOn,
	"slot-off": actionSlotOff,
}

func main() {
	module.InitLogging()
	initApp()
	os.Exit(module.Run(handlers, "action"))
}
