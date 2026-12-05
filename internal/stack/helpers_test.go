package stack

import (
	"errors"

	"gomobile/internal/deeplink"
)

func parseForTest(raw string) (*deeplink.Link, error) { return deeplink.Parse(raw) }

func errorsIs(err, target error) bool { return errors.Is(err, target) }
