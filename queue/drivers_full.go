//go:build !axon_core

package queue

func defaultDrivers() []Driver {
	return []Driver{
		redisDriver{}, databaseDriver{}, syncDriver{},
		rocketmqDriver{}, rabbitmqDriver{}, nsqDriver{},
	}
}
