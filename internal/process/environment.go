package process

// AccountEnvironment brackets the allowlisted environment without looking up
// an image path. A removed executable can leave an unrelated daemon alive.
func AccountEnvironment(pid PID) (map[string]string, error) {
	before, err := accountProcessStart(pid)
	if err != nil {
		return nil, err
	}
	env, err := observeEnvironment(pid)
	if err != nil {
		return nil, err
	}
	after, err := accountProcessStart(pid)
	if err != nil {
		return nil, err
	}
	if before != after {
		return nil, ErrForegroundMismatch
	}
	return env, nil
}
