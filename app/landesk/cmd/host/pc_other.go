//go:build !linux

package main

func pcCommand() (bool, error) { return false, nil }
func event(kind, text string)  {}
