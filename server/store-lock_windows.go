package server

// lockStore does nothing on Windows; see store-lock_unix.go.
func lockStore(string) (func(), error) {
	return func() {}, nil
}
