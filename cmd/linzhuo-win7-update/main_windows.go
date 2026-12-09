// The Windows 7 viewer runs this helper outside its sandboxed renderer.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"lanremote/internal/update"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	check := len(args) == 1 && args[0] == "check"
	install := len(args) == 2 && args[0] == "install"
	if !check && !install {
		return errors.New("usage: win7-update check | install <version>")
	}
	client, err := update.NewWindows7Client()
	if err != nil {
		return err
	}
	client.CleanupWindows7Stages()
	ctx := context.Background()
	release, err := client.Check(ctx)
	if err != nil {
		return err
	}
	if check {
		version := ""
		if release != nil {
			version = release.Version()
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]string{"version": version})
	}
	if release == nil || release.Version() != args[1] {
		return errors.New("所选版本已变更，请再次检查更新")
	}
	stage, err := client.Stage(ctx, release, nil)
	if err != nil {
		return err
	}
	if err := stage.Start(); err != nil {
		_ = stage.Close()
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]bool{"started": true})
}
