package main

import (
	"os"

	"github.com/sirupsen/logrus"
)

var (
	workDir string
)

func init() {
	workDir = os.Getenv("WORK_DIR")
	if workDir == "" {
		workDir = "/work"
	}

	logrus.SetReportCaller(false)
}
