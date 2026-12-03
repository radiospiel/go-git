package packfile

import (
	"bufio"
	"io"
)

// scannerReader has the following characteristics:
//   - Provides an io.SeekReader impl for bufio.Reader, when the underlying
//     reader supports it.
//   - Keeps track of the current read position, for when the underlying reader
//     isn't an io.SeekReader, but we still want to know the current offset.
//   - Writes to the hash writer every byte that is consumed from rbuf, in
//     stream order.
//
// Bytes are captured as they enter rbuf, not as they leave it. That lets
// callers read from rbuf directly, which zlib needs to take the fast
// *bufio.Reader decode path. A byte that has entered rbuf is written to the
// hash writer only once it has been consumed, which is when the logical
// position (filled minus rbuf.Buffered) has moved past it. commit performs
// that write. It runs before every refill of rbuf and on Flush, so the hash
// writer always sees exactly the consumed bytes at object boundaries.
//
// A read of a single object by offset has no use for the hash writer: the
// index already holds the object's CRC, and the pack checksum covers the
// whole pack. seekUnhashed starts such a read. Until the next Seek, bytes
// are neither captured nor hashed, and only the position is tracked.
//
// scannerReader is not thread-safe.
type scannerReader struct {
	reader io.Reader
	crc    io.Writer
	rbuf   *bufio.Reader
	offset int64
	seeker io.Seeker
	// unhashed is set between a seekUnhashed and the next Seek. While it
	// is set, pending, head and committed are not maintained.
	unhashed bool

	src       teeSource
	base      int64
	filled    int64
	committed int64
	// pending[head:] holds bytes that entered rbuf but are not hashed yet.
	pending []byte
	head    int
}

// teeSource sits between rbuf and the underlying reader. It records every
// byte handed to rbuf so commit can hash it once it has been consumed.
type teeSource struct {
	sr *scannerReader
}

func (t *teeSource) Read(p []byte) (int, error) {
	sr := t.sr
	if err := sr.commit(); err != nil {
		return 0, err
	}
	if sr.unhashed {
		n, err := sr.reader.Read(p)
		sr.filled += int64(n)
		return n, err
	}
	// Every byte before head is hashed. A refill usually follows a fully
	// consumed buffer, so the slide below moves few or no bytes.
	if sr.head > 0 {
		n := copy(sr.pending, sr.pending[sr.head:])
		sr.pending = sr.pending[:n]
		sr.head = 0
	}
	n, err := sr.reader.Read(p)
	if n > 0 {
		sr.pending = append(sr.pending, p[:n]...)
		sr.filled += int64(n)
	}
	return n, err
}

func newScannerReader(r io.Reader, h io.Writer, rbuf *bufio.Reader) *scannerReader {
	if rbuf == nil {
		rbuf = bufio.NewReader(nil)
	}

	sr := &scannerReader{
		rbuf: rbuf,
		crc:  h,
	}
	sr.src.sr = sr
	sr.Reset(r)

	return sr
}

func (r *scannerReader) resetTracking() {
	r.base = r.offset
	r.filled = 0
	r.committed = 0
	r.pending = r.pending[:0]
	r.head = 0
	r.rbuf.Reset(&r.src)
}

func (r *scannerReader) Reset(reader io.Reader) {
	r.reader = reader
	r.offset = 0
	r.unhashed = false

	r.seeker = nil

	// Implementing io.Seeker does not mean being able to seek: an os.File
	// that is a pipe does, and fails every Seek. Only a source that moves
	// to its start is taken to seek.
	if seeker, ok := r.reader.(io.ReadSeeker); ok {
		if offset, err := seeker.Seek(0, io.SeekStart); err == nil {
			r.seeker = seeker
			r.offset = offset
		}
	}
	r.resetTracking()
}

// commit writes the consumed but not yet hashed bytes to the hash writer and
// brings offset up to date with reads that bypassed scannerReader.
func (r *scannerReader) commit() error {
	consumed := r.filled - int64(r.rbuf.Buffered())
	r.offset = r.base + consumed
	if r.unhashed {
		return nil
	}
	k := consumed - r.committed
	if k <= 0 {
		return nil
	}
	var err error
	if r.crc != nil {
		_, err = r.crc.Write(r.pending[r.head : r.head+int(k)])
	}
	r.head += int(k)
	r.committed = consumed
	return err
}

func (r *scannerReader) Read(p []byte) (n int, err error) {
	n, err = r.rbuf.Read(p)
	r.offset += int64(n)
	return n, err
}

func (r *scannerReader) ReadByte() (b byte, err error) {
	b, err = r.rbuf.ReadByte()
	if err == nil {
		r.offset++
	}
	return b, err
}

// Flush hashes every byte consumed so far.
func (r *scannerReader) Flush() error {
	return r.commit()
}

// Seek seeks to a location. If the underlying reader is not an io.ReadSeeker,
// then only whence=io.SeekCurrent is supported, any other operation fails.
func (r *scannerReader) Seek(offset int64, whence int) (int64, error) {
	if err := r.commit(); err != nil {
		return -1, err
	}

	if r.seeker == nil {
		if whence != io.SeekCurrent || offset != 0 {
			return -1, ErrSeekNotSupported
		}
	}

	if whence == io.SeekCurrent && offset == 0 {
		return r.offset, nil
	}

	var err error
	r.offset, err = r.seeker.Seek(offset, whence)
	r.unhashed = false
	r.resetTracking()

	return r.offset, err
}

// seekUnhashed moves to offset, counted from the start, to read a single
// object. Nothing read from there on reaches the hash writer, until the
// next Seek.
//
// When rbuf already holds the byte at offset, it is kept and the bytes
// before offset are dropped. Reading an entry's content right after its
// header, or the entry that follows it, then costs no read of the
// underlying reader.
func (r *scannerReader) seekUnhashed(offset int64) error {
	if err := r.commit(); err != nil {
		return err
	}
	if r.seeker == nil {
		return ErrSeekNotSupported
	}

	if skip := offset - r.offset; r.unhashed && skip >= 0 && skip <= int64(r.rbuf.Buffered()) {
		_, err := r.rbuf.Discard(int(skip))
		r.offset = offset
		return err
	}

	var err error
	r.offset, err = r.seeker.Seek(offset, io.SeekStart)
	r.unhashed = true
	r.resetTracking()

	return err
}
