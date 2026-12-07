// Local field decoders are installed alongside experiment launch scripts.
package fieldtrials

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"aquasim-standalone/internal/fieldtrials/decoder"
)

const adapterSuffix = ".adapter.js"
const adapterSnapshot = "decoder.js"
const maxAdapterSource = decoder.MaxSource

var adapterPool = decoder.NewPool(os.Executable)

func CloseAdapterWorkers() { adapterPool.Close() }

var localAdapterID = regexp.MustCompile("^[a-z0-9_-]{1,80}$")

func adapterList(dir string) ([]adapter, error) {
	items := append([]adapter(nil), adapters...)
	files, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return items, nil
	}
	if err != nil {
		return nil, err
	}
	for _, file := range files {
		id, ok := strings.CutSuffix(file.Name(), adapterSuffix)
		if !ok || !file.Type().IsRegular() || !localAdapterID.MatchString(id) {
			continue
		}
		if _, builtin := findAdapter(id); !builtin {
			items = append(items, adapter{ID: id, Name: id, Editable: true})
		}
	}
	return items, nil
}

func readAdapterFile(dir, name string) ([]byte, error) {
	st, err := os.Lstat(filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > maxAdapterSource {
		return nil, fmt.Errorf("适配器须为不超过 256 KiB 的普通文件")
	}
	f, err := os.OpenInRoot(dir, name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxAdapterSource+1))
	if len(data) > maxAdapterSource {
		return nil, fmt.Errorf("适配器文件超过 256 KiB")
	}
	return data, err
}

// Compile and check the installed file before recording its exact bytes with a run.
func adapterSource(dir, id string) ([]byte, error) {
	if _, ok := findAdapter(id); ok {
		return nil, nil
	}
	if !localAdapterID.MatchString(id) {
		return nil, bad("适配器编号无效")
	}
	name := id + adapterSuffix
	data, err := readAdapterFile(dir, name)
	if err == nil {
		_, err = compileAdapter(id, data)
	}
	if err != nil {
		return nil, bad(fmt.Sprintf("加载适配器 %s 失败：%v", name, err))
	}
	return data, nil
}

func runAdapter(dir string, info run) (adapter, error) {
	if !info.LocalAdapter {
		if info.Adapter == "" {
			info.Adapter = "raw"
		}
		if a, ok := findAdapter(info.Adapter); ok {
			return a, nil
		}
		return adapter{}, fmt.Errorf("未知场次适配器 %q", info.Adapter)
	}
	data, err := readAdapterFile(dir, adapterSnapshot)
	if err != nil {
		return adapter{}, fmt.Errorf("读取场次适配器失败：%w", err)
	}
	return compileAdapter(info.Adapter, data)
}

func compileAdapter(id string, data []byte) (adapter, error) {
	source := string(data)
	if _, err := adapterPool.Call(id, source, nil, true); err != nil {
		return adapter{}, err
	}
	return adapter{ID: id, Name: id, decode: func(frame []byte) (*decoded, error) {
		result, err := adapterPool.Call(id, source, frame, false)
		if err != nil {
			return nil, err
		}
		var d decoded
		if err := json.Unmarshal(result, &d); err != nil {
			return nil, fmt.Errorf("适配器返回格式错误：%w", err)
		}
		if d.Sender < 1 || d.Sender > 65535 || strings.TrimSpace(d.Kind) == "" {
			return nil, errors.New("适配器需要返回有效的 sender 和 kind")
		}
		for _, r := range d.Reports {
			if r.Node < 1 || r.Node > 65535 {
				return nil, errors.New("适配器返回的位置报告节点无效")
			}
		}
		return &d, nil
	}}, nil
}
