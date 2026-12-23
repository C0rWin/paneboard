package main

import (
	"bufio"
	"bytes"
	"io"
	"os"
)

// lineFile follows an append-only jsonl transcript for a tailer.
type lineFile struct {
	path    string
	off     int64
	partial []byte // a trailing line the writer has not finished yet
}

// follow hands handle each complete line appended since the last call. On the first read only
// lines in the last fullWindow bytes are inWindow. A file that shrank was rewritten: reset is
// called so the tailer can drop its state, then the file is read from the start.
func (f *lineFile) follow(reset func(), handle func(line []byte, inWindow bool)) error {
	fh, err := os.Open(f.path)
	if err != nil {
		return err
	}
	defer fh.Close()
	st, err := fh.Stat()
	if err != nil {
		return err
	}
	if st.Size() < f.off {
		f.off, f.partial = 0, nil
		reset()
	}
	if st.Size() == f.off {
		return nil
	}
	window := int64(0)
	if f.off == 0 {
		window = st.Size() - fullWindow
	}
	if _, err := fh.Seek(f.off, io.SeekStart); err != nil {
		return err
	}
	r := bufio.NewReaderSize(fh, 1<<20)
	for {
		line, err := r.ReadBytes('\n')
		if n := len(line); n > 0 {
			start := f.off - int64(len(f.partial))
			f.off += int64(n)
			if line[n-1] == '\n' {
				if len(f.partial) > 0 {
					line = append(f.partial, line...)
					f.partial = nil
				}
				handle(bytes.TrimSuffix(line, []byte("\n")), start >= window)
			} else {
				f.partial = append(f.partial, line...)
			}
		}
		if err != nil {
			return nil
		}
	}
}
