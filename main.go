package main

import (
	"errors"
	"fmt"
	"os"

	"charm.land/log/v2"
	"github.com/djohts/tpc-truckersmp/config"
	"github.com/djohts/tpc-truckersmp/constants"
	"github.com/djohts/tpc-truckersmp/tui"
	"github.com/djohts/tpc-truckersmp/utils"
	"github.com/djohts/tpc-truckersmp/watcher"
)

func main() {
	log.SetTimeFormat("15:04:05")

	if err := tui.Run(constants.APP_VERSION, work); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

// work runs behind the interface until something goes wrong.
func work() error {
	if err := config.Init(); err != nil {
		return err
	}

	documents, err := utils.GetDocumentsPath()
	if err != nil {
		return err
	}
	constants.DocumentsPath = documents

	if config.Get().Debug {
		log.SetReportCaller(true)
		log.SetLevel(log.DebugLevel)
		log.SetTimeFormat("15:04:05.000")
		log.Debug("Debug mode enabled")
	}

	if config.Get().Auto && config.Get().Keybinds.Quicksave == "" {
		return errors.New("set keybinds.quicksave in config.yaml to use auto mode")
	}

	return watcher.Run()
}
