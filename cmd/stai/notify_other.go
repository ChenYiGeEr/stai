//go:build !darwin && !linux

package main

func notifyOS(_, _, _ string) {}

func dialogEdit(_ string) (string, bool) {
	return "", false
}
