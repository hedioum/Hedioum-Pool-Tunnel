package client

import (
	"context"
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	// The test servers do not exist: Share hands the token on as it is. The egress
	// package tests ShareToken against a real server.
	makeShareToken = func(_ context.Context, token, _ string, _ *SharedUser) (string, *SharedUser, error) {
		return token, nil, nil
	}
	os.Exit(m.Run())
}
