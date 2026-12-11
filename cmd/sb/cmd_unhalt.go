package main

import (
	"errors"
	"fmt"

	"scranton-branch-herdr/internal/office"
)

func init() {
	register("unhalt", "lift your halt of an agent (not the cost breaker's): unhalt <name>", cmdUnhalt)
}

func cmdUnhalt(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: sb unhalt <name>")
	}
	c, h, err := openHive()
	if err != nil {
		return err
	}
	msg, err := office.Unhalt(h, args[0])
	if err != nil {
		return err
	}
	_, _ = office.RouteAndWake(c, h) // its waiting mail
	fmt.Println(msg)
	return nil
}
