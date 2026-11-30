//go:build !windows

package main

// Вне Windows у файлов нет «скрытого» атрибута — делать нечего.
func hideUpdateFile(string)   {}
func unhideUpdateFile(string) {}
