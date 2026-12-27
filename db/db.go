// Package db はテーブルの定義を持つ。
package db

import (
	"embed"
	"io/fs"
)

//go:embed migrations/*.sql
var files embed.FS

// Migrations はテーブルの変更履歴を返す。
func Migrations() fs.FS {
	sub, err := fs.Sub(files, "migrations")
	if err != nil {
		panic(err) // 埋め込んだ場所の名前が違うときだけ起きる
	}
	return sub
}
