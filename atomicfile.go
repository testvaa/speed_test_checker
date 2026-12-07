package main

// atomicfile.go — запись файлов «всё или ничего»: временный файл в том же
// каталоге → Sync → Close → Rename. Выключение питания посреди записи
// оставляет либо старый файл, либо новый, но не обрезанный.

import (
	"os"
	"path/filepath"
)

// writeFileAtomic атомарно заменяет path содержимым data. Временный файл
// уникален (CreateTemp), поэтому две одновременные записи не портят друг
// друга; при ошибке временный файл удаляется.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			_ = f.Close()
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp, perm); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	ok = true
	return nil
}
