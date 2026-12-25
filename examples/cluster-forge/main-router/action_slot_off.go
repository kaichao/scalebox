package main

import (
	"github.com/sirupsen/logrus"
)

// actionSlotOff handles node-agent teardown callbacks. Host state transitions
// are managed by the platform; nothing to do here.
func actionSlotOff(body string, headers map[string]string) error {
	logrus.Infof("slot-off received: cluster=%s body=%s", headers["cluster"], body)
	return nil
}
