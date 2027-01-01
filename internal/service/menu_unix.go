//go:build !windows

package service

// offer is for the menu of Explorer.
func offer(string, []string) error { return nil }

func withdraw() error { return nil }
