package mobilecore

// Most tests change the mock box behind the core's back (a device joins, a
// counter moves, a rule appears) and read it again at once: the core's page
// cache (#154), on real time, would answer from before the change. They run
// without it; home_test.go turns it on, on a fake clock.
func init() { defaultPageCache = 0 }
