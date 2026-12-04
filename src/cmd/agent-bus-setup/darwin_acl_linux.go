package main

import "os"

func darwinFileACL(*os.File) ([]byte, error) { return nil, nil }

func removeDarwinFileACL(*os.File) error { return nil }
