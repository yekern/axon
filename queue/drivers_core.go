package queue

var builtinDrivers = []Driver{redisDriver{}, databaseDriver{}, syncDriver{}}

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
