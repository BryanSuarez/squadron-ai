package cli

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// update reemplaza este binario por la última versión publicada, después de
// verificar su checksum, e instala las skills que trae la versión nueva.
func (a app) update(ctx context.Context, args []string) error {
	fs := flags("update")
	check := fs.Bool("check", false, "solo decir si hay una versión nueva")
	force := fs.Bool("force", false, "reemplazar aunque este sq no sea una versión publicada")
	target := fs.String("path", "", "binario a reemplazar; vacío = este")
	if err := parse(fs, args); err != nil {
		return err
	}
	latest, err := a.latestRelease(ctx)
	if err != nil {
		return err
	}
	older, known := olderThan(Version, latest)
	out := map[string]any{"current": Version, "latest": latest, "updated": false}
	switch {
	case known && !older:
		out["reason"] = "ya estás en la última versión"
		return a.print(out)
	case !known && !*force:
		out["reason"] = "este sq se compiló desde el código y puede ir por delante de la versión publicada; usa -force para reemplazarlo"
		return a.print(out)
	case *check:
		out["reason"] = "hay una versión nueva: corre sq update"
		return a.print(out)
	}

	self := *target == ""
	if self {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		*target = exe
	}
	// Si sq es un enlace (~/.local/bin/sq → ~/go/bin/sq), se reemplaza el
	// archivo real para no romper el enlace.
	if real, err := filepath.EvalSymlinks(*target); err == nil {
		*target = real
	}

	tmp, err := os.MkdirTemp("", "sq-update-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	asset := fmt.Sprintf("sq_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	if _, err := a.gh(ctx, nil, nil, "release", "download", latest, "-R", releaseRepo,
		"-p", asset, "-p", "checksums.txt", "-D", tmp); err != nil {
		return fmt.Errorf("descargar %s %s: %w", latest, asset, err)
	}
	if err := verifyChecksum(filepath.Join(tmp, "checksums.txt"), filepath.Join(tmp, asset)); err != nil {
		return err
	}
	if err := replaceBinary(filepath.Join(tmp, asset), *target); err != nil {
		return err
	}
	out["updated"], out["path"] = true, *target

	// Las skills viajan dentro del binario: las instala el sq nuevo, no este.
	if self {
		skills, err := exec.CommandContext(ctx, *target, "skills", "install").CombinedOutput()
		if err != nil {
			out["skills"] = "falló: " + strings.TrimSpace(string(skills)) + "; corre sq skills install"
		} else {
			out["skills"] = "instaladas: reinicia Claude Code, Codex y T3 Code"
		}
	}
	return a.print(out)
}

// verifyChecksum compara el sha256 del archivo con su línea en checksums.txt.
func verifyChecksum(sums, file string) error {
	f, err := os.Open(sums)
	if err != nil {
		return err
	}
	defer f.Close()
	name := filepath.Base(file)
	var want string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == name {
			want = fields[0]
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if want == "" {
		return fmt.Errorf("checksums.txt no trae %s", name)
	}
	data, err := os.Open(file)
	if err != nil {
		return err
	}
	defer data.Close()
	h := sha256.New()
	if _, err := io.Copy(h, data); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fmt.Errorf("el checksum de %s no coincide (esperado %s, obtenido %s): no se instala", name, want, got)
	}
	return nil
}

// replaceBinary extrae sq del tar.gz junto al destino y lo mueve encima en un
// solo paso: si algo falla a mitad, el binario viejo queda intacto.
func replaceBinary(archive, target string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("%s no trae el binario sq", filepath.Base(archive))
		}
		if err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg || filepath.Base(h.Name) != "sq" {
			continue
		}
		tmp, err := os.CreateTemp(filepath.Dir(target), ".sq-new-")
		if err != nil {
			return err
		}
		_, err = io.Copy(tmp, io.LimitReader(tr, 200<<20))
		if cerr := tmp.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			err = os.Chmod(tmp.Name(), 0o755)
		}
		if err == nil {
			err = os.Rename(tmp.Name(), target)
		}
		if err != nil {
			os.Remove(tmp.Name())
		}
		return err
	}
}
