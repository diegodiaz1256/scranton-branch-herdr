package main

import (
	"errors"
	"fmt"
	"strings"

	"scranton-branch-herdr/internal/office"
)

func init() {
	register("halt", "stop an agent's current turn (it stays up): halt <name>", cmdHalt)
	register("steer", "give a working agent a note from you, mid-turn: steer <name> <text>", cmdSteer)
}

func cmdHalt(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: sb halt <name>")
	}
	_, h, err := openHive()
	if err != nil {
		return err
	}
	msg, err := office.Halt(h, args[0])
	if err != nil {
		return err
	}
	fmt.Println(msg)
	return nil
}

func cmdSteer(args []string) error {
	if len(args) < 2 {
		return errors.New("usage: sb steer <name> <text>")
	}
	c, h, err := openHive()
	if err != nil {
		return err
	}
	msg, err := office.Steer(c, h, args[0], strings.Join(args[1:], " "))
	if err != nil {
		return err
	}
	fmt.Println(msg)
	return nil
}
