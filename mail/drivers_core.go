package mail

var builtinDrivers = []Driver{smtpDriver{}, logDriver{}}

func registerBuiltin(d Driver) {
	if d != nil {
		builtinDrivers = append(builtinDrivers, d)
	}
}

func defaultDrivers() []Driver {
	out := make([]Driver, len(builtinDrivers))
	copy(out, builtinDrivers)
	return out
}
