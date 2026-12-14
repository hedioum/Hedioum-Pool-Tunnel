//go:build !darwin

package client

func watchRoutes(chan<- struct{}) {}
