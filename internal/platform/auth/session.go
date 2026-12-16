// Package auth provides helpers for the cookie-backed panel session.
package auth

import (
	"errors"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
)

// SessionKey is the session value storing the authenticated username.
const SessionKey = "username"

// ErrNoSession reports that the sessions middleware did not install a session
// on the request context.
var ErrNoSession = errors.New("session middleware not installed")

func sessionOf(c *gin.Context) sessions.Session {
	if c == nil {
		return nil
	}
	v, ok := c.Get(sessions.DefaultKey)
	if !ok || v == nil {
		return nil
	}
	s, _ := v.(sessions.Session)
	return s
}

// GetUser returns the authenticated username, or "" when unauthenticated or
// when no session middleware is active.
func GetUser(c *gin.Context) string {
	s := sessionOf(c)
	if s == nil {
		return ""
	}
	username, _ := s.Get(SessionKey).(string)
	return username
}

// SetUser stores username in the session and persists it.
func SetUser(c *gin.Context, username string) error {
	s := sessionOf(c)
	if s == nil {
		return ErrNoSession
	}
	s.Set(SessionKey, username)
	return s.Save()
}

// Clear removes all session values and persists the cleared session.
func Clear(c *gin.Context) error {
	s := sessionOf(c)
	if s == nil {
		return ErrNoSession
	}
	s.Clear()
	return s.Save()
}
