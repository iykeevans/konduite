package auth

// BearerToken returns the token in an Authorization header value, and false
// when the header is not a Bearer credential. Runtime routes that sit outside
// the Supabase middleware use it too.
func BearerToken(header string) (string, bool) {
	return bearer(header)
}
