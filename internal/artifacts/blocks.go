package artifacts

import (
	"crypto/sha256"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

func blocksDir(stage string) string {
	return filepath.Join(".blocks", filepath.Dir(stage))
}

func blockPath(stage, id string) string {
	return filepath.Join(blocksDir(stage), fmt.Sprintf("%x", sha256.Sum256([]byte(id))))
}

func putBlock(root *os.Root, stage, id string, body io.Reader) error {
	if _, err := root.Stat(filepath.Dir(stage)); err != nil {
		return err
	}
	if err := root.MkdirAll(blocksDir(stage), 0o755); err != nil {
		return err
	}
	// A previous block list is stale until the client submits it again.
	if err := root.Remove(stage); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return writeUpload(root, blockPath(stage, id), body)
}

func copyPart(root *os.Root, out *os.File, path string) error {
	f, err := root.Open(path)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, f)
	return errors.Join(err, f.Close())
}

func assembleBlocks(root *os.Root, stage string, body io.Reader) error {
	if _, err := root.Stat(blocksDir(stage)); errors.Is(err, fs.ErrNotExist) {
		// Older clients uploaded an unnumbered initial block and appendBlock calls.
		_, err = root.Stat(stage)
		return err
	} else if err != nil {
		return err
	}
	var list struct {
		XMLName xml.Name `xml:"BlockList"`
		Entries []struct {
			XMLName xml.Name
			ID      string `xml:",chardata"`
		} `xml:",any"`
	}
	if err := xml.NewDecoder(body).Decode(&list); err != nil || len(list.Entries) == 0 {
		return fs.ErrInvalid
	}
	return stageFile(root, stage, func(out *os.File) error {
		for _, entry := range list.Entries {
			switch entry.XMLName.Local {
			case "Latest", "Uncommitted", "Committed":
			default:
				return fs.ErrInvalid
			}
			if err := copyPart(root, out, blockPath(stage, entry.ID)); err != nil {
				return err
			}
		}
		return nil
	})
}
