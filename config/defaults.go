package config

import "github.com/spf13/viper"

// defaults registers the built-in default for every leaf key via viper's
// SetDefault. Every leaf is registered (even empty ones) so that AXON_* env
// overrides are discoverable by Unmarshal.
func defaults(v *viper.Viper) {
	// app
	v.SetDefault("app.name", "axon")
	v.SetDefault("app.env", "local")
	v.SetDefault("app.url", "")
	v.SetDefault("app.key", "")
	v.SetDefault("app.previous_key", "")
	v.SetDefault("app.previous_keys", []string{})
	v.SetDefault("app.timezone", "UTC")
	v.SetDefault("app.id_strategy", "snowflake")
	v.SetDefault("app.snowflake_node", 1)

	// server
	v.SetDefault("server.host", "0.0.0.0")
	v.SetDefault("server.port", 8080)
	v.SetDefault("server.read_timeout", 10)
	v.SetDefault("server.write_timeout", 10)
	v.SetDefault("server.read_header_timeout", 5)
	v.SetDefault("server.idle_timeout", 60)
	v.SetDefault("server.shutdown_timeout", 10)
	v.SetDefault("server.max_body_bytes", 8388608)
	v.SetDefault("server.trusted_proxies", []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"})

	// database (per-connection defaults are applied by the database provider)
	v.SetDefault("database.default", "main")

	// redis
	v.SetDefault("redis.enabled", true)
	v.SetDefault("redis.addr", "127.0.0.1:6379")
	v.SetDefault("redis.password", "")
	v.SetDefault("redis.db", 0)
	v.SetDefault("redis.pool_size", 100)

	// http_client
	v.SetDefault("http_client.timeout", 10)
	v.SetDefault("http_client.connect_timeout", 3)
	v.SetDefault("http_client.retry", 2)
	v.SetDefault("http_client.retry_wait", "200ms")
	v.SetDefault("http_client.retry_max_wait", "2s")
	v.SetDefault("http_client.max_idle_conns", 100)
	v.SetDefault("http_client.max_idle_conns_per_host", 10)
	v.SetDefault("http_client.max_response_bytes", int64(10<<20))
	v.SetDefault("http_client.allowed_schemes", []string{"http", "https"})
	v.SetDefault("http_client.allowed_hosts", []string{})
	v.SetDefault("http_client.allow_private_ips", false)
	v.SetDefault("http_client.max_redirects", 10)
	v.SetDefault("http_client.skip_verify", false)

	// cache
	v.SetDefault("cache.driver", "memory")
	v.SetDefault("cache.default_ttl", "5m")
	v.SetDefault("cache.database.table", "cache_entries")

	// jwt (multi-guard; per-guard defaults applied by auth.NewJWTManager)
	v.SetDefault("jwt.enabled", true)
	v.SetDefault("jwt.default", "default")
	v.SetDefault("jwt.secret", "")

	// log
	v.SetDefault("log.level", "info")
	v.SetDefault("log.format", "console")
	v.SetDefault("log.output", "stdout")
	v.SetDefault("log.gorm_level", "warn")
	v.SetDefault("log.slow_sql", 200)
	v.SetDefault("log.file.path", "./storage/logs/app.log")
	v.SetDefault("log.file.max_size", 100)
	v.SetDefault("log.file.max_age", 30)
	v.SetDefault("log.file.max_backups", 30)
	v.SetDefault("log.file.daily", true)
	v.SetDefault("log.file.local_time", true)
	v.SetDefault("log.file.compress", true)

	// ws
	v.SetDefault("ws.enabled", true)
	v.SetDefault("ws.path", "/ws")
	v.SetDefault("ws.handshake_timeout", 10)
	v.SetDefault("ws.heartbeat", 30)
	v.SetDefault("ws.bus_enabled", true)
	v.SetDefault("ws.bus_channel", "")
	v.SetDefault("ws.allowed_origins", []string{})

	// storage
	v.SetDefault("storage.default", "local")
	v.SetDefault("storage.disks.local.driver", "local")
	v.SetDefault("storage.disks.local.path", "/storage")

	// queue
	v.SetDefault("queue.enabled", true)
	v.SetDefault("queue.driver", "redis")
	v.SetDefault("queue.concurrency", 10)
	v.SetDefault("queue.retry_max", 3)
	v.SetDefault("queue.redis.stream", "events")
	v.SetDefault("queue.redis.group", "app-consumer")
	v.SetDefault("queue.redis.stream_max_len", 10000)
	v.SetDefault("queue.database.table", "queue_jobs")
	v.SetDefault("queue.database.poll_interval", "100ms")
	v.SetDefault("queue.rocketmq.endpoint", "")
	v.SetDefault("queue.rocketmq.access_key", "")
	v.SetDefault("queue.rocketmq.secret_key", "")
	v.SetDefault("queue.rocketmq.producer_group", "")
	v.SetDefault("queue.rocketmq.consumer_group", "")
	v.SetDefault("queue.rocketmq.probe_mode", "unverified")
	v.SetDefault("queue.rabbitmq.url", "")
	v.SetDefault("queue.rabbitmq.exchange", "")
	v.SetDefault("queue.nsq.nsqd", []string{})
	v.SetDefault("queue.nsq.lookupd", []string{})

	// i18n
	v.SetDefault("i18n.enabled", true)
	v.SetDefault("i18n.default", "zh")
	v.SetDefault("i18n.languages", []string{"zh", "en"})
	v.SetDefault("i18n.dir", "./locales")

	// cron
	v.SetDefault("cron.enabled", true)
	v.SetDefault("cron.timezone", "")
	v.SetDefault("cron.lock_ttl", 60)

	// captcha
	v.SetDefault("captcha.mode", "image")
	v.SetDefault("captcha.type", "digit")
	v.SetDefault("captcha.length", 4)
	v.SetDefault("captcha.width", 120)
	v.SetDefault("captcha.height", 40)
	v.SetDefault("captcha.behavior_type", "slide")
	v.SetDefault("captcha.tolerance", 5)
	v.SetDefault("captcha.ttl", 120)

	// sms
	v.SetDefault("sms.driver", "log")
	v.SetDefault("sms.default_sign", "")
	v.SetDefault("sms.aliyun.access_key_id", "")
	v.SetDefault("sms.aliyun.access_secret", "")
	v.SetDefault("sms.aliyun.endpoint", "")
	v.SetDefault("sms.aliyun.sign_name", "")
	v.SetDefault("sms.tencent.secret_id", "")
	v.SetDefault("sms.tencent.secret_key", "")
	v.SetDefault("sms.tencent.region", "")
	v.SetDefault("sms.tencent.sdk_app_id", "")
	v.SetDefault("sms.tencent.sign_name", "")
	v.SetDefault("sms.huawei.access_key", "")
	v.SetDefault("sms.huawei.secret_key", "")
	v.SetDefault("sms.huawei.region", "")
	v.SetDefault("sms.huawei.endpoint", "")
	v.SetDefault("sms.huawei.sign_id", "")
	v.SetDefault("sms.huawei.sender", "")

	// mail
	v.SetDefault("mail.driver", "log")
	v.SetDefault("mail.from", "")
	v.SetDefault("mail.smtp.host", "")
	v.SetDefault("mail.smtp.port", 0) // 0 = derive from ssl (465 implicit TLS / 587 STARTTLS)
	v.SetDefault("mail.smtp.username", "")
	v.SetDefault("mail.smtp.password", "")
	v.SetDefault("mail.smtp.ssl", false)
	v.SetDefault("mail.aliyun.access_key_id", "")
	v.SetDefault("mail.aliyun.access_secret", "")
	v.SetDefault("mail.aliyun.endpoint", "")
	v.SetDefault("mail.aliyun.account_name", "")
	v.SetDefault("mail.tencent.secret_id", "")
	v.SetDefault("mail.tencent.secret_key", "")
	v.SetDefault("mail.tencent.region", "")
	v.SetDefault("mail.tencent.from_email", "")
	v.SetDefault("mail.sendcloud.api_user", "")
	v.SetDefault("mail.sendcloud.api_key", "")
	v.SetDefault("mail.sendcloud.from", "")

	// view
	v.SetDefault("view.dir", "./views")

	// vite
	v.SetDefault("vite.enabled", false)
	v.SetDefault("vite.public_dir", "./public")
	v.SetDefault("vite.build_dir", "build")
	v.SetDefault("vite.hot_file", "hot")

	// tracing
	v.SetDefault("tracing.enabled", false)
	v.SetDefault("tracing.endpoint", "localhost:4317")
	v.SetDefault("tracing.service_name", "")
	v.SetDefault("tracing.sample_ratio", 0.1)

	// session
	v.SetDefault("session.cookie_name", "axon_session")
	v.SetDefault("session.ttl", 7200)
	v.SetDefault("session.http_only", true)
	v.SetDefault("session.secure", false)
	v.SetDefault("session.same_site", "lax")
	v.SetDefault("session.domain", "")
	v.SetDefault("session.path", "/")

	// cookie (business cookies; session.* stays separate)
	v.SetDefault("cookie.path", "/")
	v.SetDefault("cookie.domain", "")
	v.SetDefault("cookie.secure", false)
	v.SetDefault("cookie.http_only", true)
	v.SetDefault("cookie.same_site", "lax")
	v.SetDefault("cookie.max_age", 0)

	// csrf
	v.SetDefault("csrf.enabled", true)
	v.SetDefault("csrf.header_name", "X-CSRF-Token")
	v.SetDefault("csrf.field_name", "_csrf")
	v.SetDefault("csrf.safe_methods", []string{"GET", "HEAD", "OPTIONS", "TRACE"})

	// cors
	v.SetDefault("cors.allowed_origins", []string{})
	v.SetDefault("cors.allowed_methods", []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"})
	v.SetDefault("cors.allowed_headers", []string{"Authorization", "Content-Type"})
	v.SetDefault("cors.exposed_headers", []string{})
	v.SetDefault("cors.allow_credentials", false)
	v.SetDefault("cors.max_age", 3600)

	// ratelimit
	v.SetDefault("ratelimit.enabled", true)
	v.SetDefault("ratelimit.driver", "memory")
	v.SetDefault("ratelimit.requests", 100)
	v.SetDefault("ratelimit.window", "1m")
	v.SetDefault("ratelimit.key_by", "ip")
	v.SetDefault("ratelimit.trust_proxy", false)

	// api docs (OpenAPI + Scalar UI; disabled by default, scaffold enables local)
	v.SetDefault("api_docs.enabled", false)
	v.SetDefault("api_docs.path", "/docs")
	v.SetDefault("api_docs.spec_path", "/openapi.json")
	v.SetDefault("api_docs.ui", "scalar")
	v.SetDefault("api_docs.scalar_js_url", DefaultScalarJSURL)
	v.SetDefault("api_docs.title", "")
	v.SetDefault("api_docs.description", "")
}
