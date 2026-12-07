//go:build integration

package webpush_test

import (
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
)

func user(id uuid.UUID) auth.Principal { return auth.Principal{Kind: auth.KindUser, ID: id} }
