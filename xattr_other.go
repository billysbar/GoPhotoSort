//go:build !darwin && !linux

package main

func listXattr(string, []byte) (int, error) { return 0, nil }

func getXattr(string, string, []byte) (int, error) { return 0, nil }

func setXattr(string, string, []byte) error { return nil }

func copiedXattr(string) bool { return false }
