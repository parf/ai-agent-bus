//go:build !linux && !darwin

package main

func (r *runner) configureAskAI() {}

func askAISupported(string) bool { return false }
