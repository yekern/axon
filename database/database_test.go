package database_test

import (
	"testing"

	"gorm.io/gorm"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/container"
	"github.com/yekern/axon/database"
)

func TestDSNBuild(t *testing.T) {
	mysqlDSN, err := database.BuildDSN(config.DatabaseConnection{
		Driver: "mysql", Host: "127.0.0.1", Port: 3306, Database: "app", Username: "root", Password: "secret",
	})
	if err != nil {
		t.Fatalf("mysql: %v", err)
	}
	wantMySQL := "root:secret@tcp(127.0.0.1:3306)/app?charset=utf8mb4&loc=Local&parseTime=True"
	if mysqlDSN != wantMySQL {
		t.Fatalf("mysql DSN = %q, want %q", mysqlDSN, wantMySQL)
	}

	pgDSN, err := database.BuildDSN(config.DatabaseConnection{
		Driver: "postgres", Host: "h", Port: 5432, Database: "d", Username: "u", Password: "p",
	})
	if err != nil {
		t.Fatalf("postgres: %v", err)
	}
	wantPG := "host=h port=5432 user=u password=p dbname=d sslmode=disable"
	if pgDSN != wantPG {
		t.Fatalf("postgres DSN = %q, want %q", pgDSN, wantPG)
	}

	// postgres params override the default sslmode
	pgSSL, err := database.BuildDSN(config.DatabaseConnection{
		Driver: "postgres", Host: "h", Database: "d", Params: map[string]string{"sslmode": "require"},
	})
	if err != nil {
		t.Fatalf("postgres ssl: %v", err)
	}
	if pgSSL != "host=h port=5432 user= password= dbname=d sslmode=require" {
		t.Fatalf("postgres ssl DSN = %q", pgSSL)
	}

	sqliteDSN, err := database.BuildDSN(config.DatabaseConnection{Driver: "sqlite", Database: "./storage/app.db"})
	if err != nil {
		t.Fatalf("sqlite: %v", err)
	}
	if sqliteDSN != "./storage/app.db" {
		t.Fatalf("sqlite DSN = %q", sqliteDSN)
	}

	// unknown driver
	if _, err := database.BuildDSN(config.DatabaseConnection{Driver: "oracle"}); err == nil {
		t.Fatal("expected error for unknown driver")
	}
	// missing required fields
	if _, err := database.BuildDSN(config.DatabaseConnection{Driver: "mysql"}); err == nil {
		t.Fatal("expected error for mysql without host/database")
	}
	if _, err := database.BuildDSN(config.DatabaseConnection{Driver: "sqlite"}); err == nil {
		t.Fatal("expected error for sqlite without database")
	}
}

func TestNewGorm(t *testing.T) {
	db, err := database.NewGorm(config.DatabaseConnection{Driver: "sqlite", Database: ":memory:"}, 200)
	if err != nil {
		t.Fatalf("NewGorm sqlite: %v", err)
	}

	type User struct {
		ID   uint `gorm:"primaryKey"`
		Name string
	}
	if err := db.AutoMigrate(&User{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	if err := db.Create(&User{Name: "bob"}).Error; err != nil {
		t.Fatalf("Create: %v", err)
	}
	var u User
	if err := db.First(&u, "name = ?", "bob").Error; err != nil {
		t.Fatalf("First: %v", err)
	}
	if u.Name != "bob" {
		t.Fatalf("name = %q, want bob", u.Name)
	}

	// bad driver → error, not panic
	if _, err := database.NewGorm(config.DatabaseConnection{Driver: "oracle"}, 200); err == nil {
		t.Fatal("expected error for unsupported driver")
	}
	// bad DSN (missing fields) → error immediately
	if _, err := database.NewGorm(config.DatabaseConnection{Driver: "mysql"}, 200); err == nil {
		t.Fatal("expected error for invalid mysql DSN")
	}
}

func TestMigrate(t *testing.T) {
	db, err := database.NewGorm(config.DatabaseConnection{Driver: "sqlite", Database: ":memory:"}, 0)
	if err != nil {
		t.Fatalf("NewGorm: %v", err)
	}

	type Order struct {
		ID   uint `gorm:"primaryKey"`
		Name string
	}
	if err := database.AutoMigrate(db, &Order{}); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	// singular table name (SingularTable naming strategy)
	if !db.Migrator().HasTable("order") {
		t.Fatal("expected singular table name 'order'")
	}
	if err := database.EnsureMigrationTable(db); err != nil {
		t.Fatalf("EnsureMigrationTable: %v", err)
	}
	if !db.Migrator().HasTable("migration") {
		t.Fatal("expected 'migration' bookkeeping table")
	}
}

type mockApp struct {
	c   *container.Container
	cfg *config.Config
}

func (m *mockApp) Container() *container.Container { return m.c }
func (m *mockApp) Config() *config.Config          { return m.cfg }

func TestDatabaseProvider(t *testing.T) {
	app := &mockApp{
		c: container.New(),
		cfg: &config.Config{
			Database: config.DatabaseConfig{
				Default: "main",
				Connections: map[string]config.DatabaseConnection{
					"main": {Driver: "sqlite", Database: ":memory:"},
				},
			},
		},
	}

	p := database.Provider()
	if p.Name() != "database" {
		t.Fatalf("name = %q", p.Name())
	}
	if err := p.Register(app); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if err := p.Boot(app); err != nil {
		t.Fatalf("Boot: %v", err)
	}

	db, err := container.Resolve[*gorm.DB](app.c, "database")
	if err != nil || db == nil {
		t.Fatalf("resolve database = %v, %v", db, err)
	}
	// sqlite in-memory still reachable after Boot ping
	if err := db.Exec("SELECT 1").Error; err != nil {
		t.Fatalf("SELECT 1: %v", err)
	}
}

func TestDatabaseProviderMissingConnection(t *testing.T) {
	app := &mockApp{
		c:   container.New(),
		cfg: &config.Config{Database: config.DatabaseConfig{Default: "nope"}},
	}
	if err := database.Provider().Register(app); err == nil {
		t.Fatal("expected error for missing connection")
	}
}
