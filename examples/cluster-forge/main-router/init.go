package main

import (
	"os"
	"strconv"
)

var (
	appID    int
	moduleID int
	workDir  string
)

// initApp loads process-level identifiers. It is called explicitly from main()
// after module.InitLogging().
func initApp() {
	workDir = os.Getenv("WORK_DIR")
	if workDir == "" {
		workDir = "/work"
	}
	appID, _ = strconv.Atoi(os.Getenv("APP_ID"))
	moduleID, _ = strconv.Atoi(os.Getenv("MODULE_ID"))
}
