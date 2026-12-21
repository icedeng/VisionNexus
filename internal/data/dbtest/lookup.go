// Package dbtest 提供只在存储层测试中使用的 PostgreSQL 查询检查。
package dbtest

import (
	"context"
	"fmt"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/ixugo/goddd/pkg/orm"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func Open(t *testing.T) (*gorm.DB, sqlmock.Sqlmock) {
	t.Helper()
	conn, expect, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		expect.ExpectClose()
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
		if err := expect.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: conn}), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	return db, expect
}

func Lookup[T any](t *testing.T, expect sqlmock.Sqlmock, table string, get func(context.Context, *T, ...orm.QueryOption) error) T {
	t.Helper()
	const id = "jack"
	query := fmt.Sprintf(`SELECT \* FROM "%s" WHERE id=\$1 (.+) LIMIT \$2`, table)
	expect.ExpectQuery(query).WithArgs(id, 1).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(id))
	var row T
	if err := get(t.Context(), &row, orm.Where("id=?", id)); err != nil {
		t.Fatal(err)
	}
	return row
}
