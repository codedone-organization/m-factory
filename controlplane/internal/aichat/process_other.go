//go:build !darwin && !linux

package aichat

import "os/exec"

func configureProcess(*exec.Cmd) {}
