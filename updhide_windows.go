//go:build windows

package main

import "golang.org/x/sys/windows"

// hideUpdateFile помечает служебный файл апдейтера (.new / .new.part /
// .old / .restart.cmd) скрытым: у многих папка установки — «Загрузки»,
// и рабочие файлы обновления не должны мозолить глаза. Атрибут лишь
// косметика: ошибка не влияет на ход обновления.
func hideUpdateFile(path string) {
	_ = windows.SetFileAttributes(windows.StringToUTF16Ptr(path), windows.FILE_ATTRIBUTE_HIDDEN)
}

// unhideUpdateFile возвращает свежеустановленному exe обычный атрибут:
// он переименовывается из скрытого .new и без этого остался бы невидимым.
func unhideUpdateFile(path string) {
	_ = windows.SetFileAttributes(windows.StringToUTF16Ptr(path), windows.FILE_ATTRIBUTE_NORMAL)
}
