//go:build !linux && !darwin

package main

import (
	"context"
	"errors"
)

func lockServe(context.Context, string) (func(), error) {
	return nil, errors.New("managed dashboard lifecycle requires Linux process ownership support")
}
