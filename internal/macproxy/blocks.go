package macproxy

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Маркерные блоки: пишем только между маркерами, чужой контент не трогаем.

func UpsertBlock(path, begin, end, content string, perm os.FileMode) error {
	var b strings.Builder
	if old, err := os.ReadFile(path); err == nil {
		b.Write(old)
	}
	s := b.String()

	newBlock := begin + "\n" + strings.TrimRight(content, "\n") + "\n" + end + "\n"
	i := strings.Index(s, begin)
	if i >= 0 {
		j := strings.Index(s[i:], end)
		if j < 0 {
			return fmt.Errorf("%s: найден начальный маркер без конечного", path)
		}
		s = s[:i] + newBlock + s[i+j+len(end):]
	} else {
		if s != "" && !strings.HasSuffix(s, "\n") {
			s += "\n"
		}
		s += "\n" + newBlock
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(s), perm)
}

func RemoveBlock(path, begin, end string) (bool, error) {
	s, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	str := string(s)
	i := strings.Index(str, begin)
	if i < 0 {
		return false, nil
	}
	j := strings.Index(str[i:], end)
	if j < 0 {
		return false, fmt.Errorf("%s: маркер без пары", path)
	}
	rest := strings.TrimLeft(str[i+j+len(end):], "\n")
	out := strings.TrimRight(str[:i], "\n")
	if out != "" {
		out += "\n"
	}
	if rest != "" {
		out += "\n" + rest
	}
	return true, os.WriteFile(path, []byte(out), 0o644)
}

func HasBlock(path, begin string) bool {
	b, err := os.ReadFile(path)
	return err == nil && strings.Contains(string(b), begin)
}

// HostOutsideBlock ищет чужую запись "Host <alias>" вне наших маркеров.
func HostOutsideBlock(path, alias, begin string) (bool, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	inBlock := false
	for _, line := range strings.Split(string(b), "\n") {
		t := strings.TrimSpace(line)
		if strings.Contains(line, begin) {
			inBlock = true
			continue
		}
		if strings.Contains(t, "# <<< macproxy") {
			inBlock = false
			continue
		}
		if !inBlock && (t == "Host "+alias || strings.HasPrefix(t, "Host "+alias+" ")) {
			return true, nil
		}
	}
	return false, nil
}
