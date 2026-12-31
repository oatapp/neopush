// Package protocol implements the NeoPush 16-byte binary framing codec, compression, and message wire codecs.
// It has zero network, HTTP, WebSocket, or storage dependencies so transport engines can be swapped freely.
package protocol

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/klauspost/compress/zstd"
	"github.com/pierrec/lz4/v4"
)

const (
	// MagicByte identifies NeoPush binary frames.
	MagicByte byte = 0x9E
	// ProtocolVersion is the current protocol major version (v1).
	ProtocolVersion byte = 0x1
	// HeaderSize is the fixed binary header size in bytes.
	HeaderSize = 16
	// MaxBodyLen caps raw wire payload length at 64 KiB to prevent OOM.
	MaxBodyLen uint32 = 64 * 1024
	// MaxDecompressedLen caps decompressed payload length at 256 KiB to prevent compression bombs.
	MaxDecompressedLen = 256 * 1024
)

// Command identifies the frame operation code.
type Command byte

const (
	CmdAuthReq          Command = 0x01
	CmdAuthResp         Command = 0x02
	CmdPing             Command = 0x03
	CmdPong             Command = 0x04
	CmdPush             Command = 0x05
	CmdPushAck          Command = 0x06
	CmdSyncReq          Command = 0x07
	CmdSyncResp         Command = 0x08
	CmdSubReq           Command = 0x09
	CmdSubResp          Command = 0x0A
	CmdReconnect        Command = 0x0B
	CmdKick             Command = 0x0C
	CmdRevoke           Command = 0x0D
	CmdReceipt          Command = 0x0E
	CmdError            Command = 0x0F
	CmdDeviceUpdateReq  Command = 0x10
	CmdDeviceUpdateResp Command = 0x11
)

// QoS represents message delivery quality of service.
type QoS byte

const (
	QoS0 QoS = 0
	QoS1 QoS = 1
)

// Compression identifies the payload compression algorithm.
type Compression byte

const (
	CompressNone Compression = 0
	CompressLZ4  Compression = 1
	CompressZstd Compression = 2
)

// Codec identifies the payload serialization format.
type Codec byte

const (
	CodecProto Codec = 0
	CodecJSON  Codec = 1
)

var (
	// ErrInvalidMagic indicates byte 0 is not MagicByte (0x9E).
	ErrInvalidMagic = errors.New("protocol: invalid magic byte")
	// ErrUnsupportedVersion indicates an unsupported protocol version in VerExt.
	ErrUnsupportedVersion = errors.New("protocol: unsupported version")
	// ErrInvalidFlags indicates reserved or unsupported bits in Flags.
	ErrInvalidFlags = errors.New("protocol: invalid flags")
	// ErrUnknownCommand indicates an unrecognized command code.
	ErrUnknownCommand = errors.New("protocol: unknown command")
	// ErrBodyTooLarge indicates raw BodyLen exceeds MaxBodyLen (64 KiB).
	ErrBodyTooLarge = errors.New("protocol: body exceeds 64 KiB limit")
	// ErrDecompressedTooLarge indicates decompressed payload exceeds MaxDecompressedLen (256 KiB).
	ErrDecompressedTooLarge = errors.New("protocol: decompressed payload exceeds 256 KiB limit")
	// ErrTruncatedFrame indicates the input buffer is shorter than the declared frame length.
	ErrTruncatedFrame = errors.New("protocol: truncated frame")
	// ErrInvalidExtHeader indicates extension header length is not a multiple of 4 bytes or exceeds 60 bytes.
	ErrInvalidExtHeader = errors.New("protocol: invalid extension header")
)

// Header represents the 16-byte fixed NeoPush frame header.
type Header struct {
	Version  byte
	ExtLen   byte // Length in 4-byte units (0..15).
	IsDup    bool
	QoS      QoS
	Compress Compression
	Codec    Codec
	Cmd      Command
	BodyLen  uint32
	SeqID    uint64
}

// Frame is a complete NeoPush protocol frame with header, optional extension header, and uncompressed Body.
type Frame struct {
	Header Header
	Ext    []byte
	Body   []byte
}

var (
	zstdEncOnce sync.Once
	zstdEnc     *zstd.Encoder
	zstdEncErr  error

	// zstdDecPool reuses single-threaded streaming decoders (zero per-decoder background goroutines)
	// so compressed frames avoid per-frame decoder allocation and goroutine churn.
	zstdDecPool sync.Pool
)

func getZstdEncoder() (*zstd.Encoder, error) {
	zstdEncOnce.Do(func() {
		zstdEnc, zstdEncErr = zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault))
	})
	return zstdEnc, zstdEncErr
}

func borrowZstdDecoder() (*zstd.Decoder, error) {
	if v := zstdDecPool.Get(); v != nil {
		return v.(*zstd.Decoder), nil
	}
	return zstd.NewReader(
		nil,
		zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderMaxMemory(MaxDecompressedLen*4),
	)
}

func releaseZstdDecoder(dec *zstd.Decoder) {
	if dec == nil {
		return
	}
	if err := dec.Reset(nil); err == nil {
		zstdDecPool.Put(dec)
	}
}

// ValidCommand reports whether cmd is a known NeoPush v1 command code.
func ValidCommand(cmd Command) bool {
	return cmd >= CmdAuthReq && cmd <= CmdDeviceUpdateResp
}

// PackFlags encodes Header flag fields into a single byte, rejecting invalid values.
func PackFlags(isDup bool, qos QoS, compress Compression, codec Codec) (byte, error) {
	if qos > QoS1 {
		return 0, fmt.Errorf("%w: qos=%d", ErrInvalidFlags, qos)
	}
	if compress > CompressZstd {
		return 0, fmt.Errorf("%w: compress=%d", ErrInvalidFlags, compress)
	}
	if codec > CodecJSON {
		return 0, fmt.Errorf("%w: codec=%d", ErrInvalidFlags, codec)
	}
	var b byte
	if isDup {
		b |= 1 << 6
	}
	b |= (byte(qos) & 0x03) << 4
	b |= (byte(compress) & 0x03) << 2
	b |= byte(codec) & 0x03
	return b, nil
}

// UnpackFlags decodes and validates the single-byte Flags field.
func UnpackFlags(b byte) (isDup bool, qos QoS, compress Compression, codec Codec, err error) {
	if b&(1<<7) != 0 {
		return false, 0, 0, 0, fmt.Errorf("%w: reserved bit7 must be 0", ErrInvalidFlags)
	}
	isDup = (b & (1 << 6)) != 0
	qos = QoS((b >> 4) & 0x03)
	compress = Compression((b >> 2) & 0x03)
	codec = Codec(b & 0x03)
	if qos > QoS1 {
		return false, 0, 0, 0, fmt.Errorf("%w: qos=%d", ErrInvalidFlags, qos)
	}
	if compress > CompressZstd {
		return false, 0, 0, 0, fmt.Errorf("%w: compress=%d", ErrInvalidFlags, compress)
	}
	if codec > CodecJSON {
		return false, 0, 0, 0, fmt.Errorf("%w: codec=%d", ErrInvalidFlags, codec)
	}
	return isDup, qos, compress, codec, nil
}

// EncodeHeader serializes a Header into a 16-byte slice.
func EncodeHeader(h Header) ([HeaderSize]byte, error) {
	var buf [HeaderSize]byte
	ver := h.Version
	if ver == 0 {
		ver = ProtocolVersion
	}
	if ver != ProtocolVersion {
		return buf, fmt.Errorf("%w: %d", ErrUnsupportedVersion, ver)
	}
	if h.ExtLen > 0x0F {
		return buf, fmt.Errorf("%w: extLen=%d exceeds 15", ErrInvalidExtHeader, h.ExtLen)
	}
	if !ValidCommand(h.Cmd) {
		return buf, fmt.Errorf("%w: 0x%02x", ErrUnknownCommand, byte(h.Cmd))
	}
	if h.BodyLen > MaxBodyLen {
		return buf, fmt.Errorf("%w: %d > %d", ErrBodyTooLarge, h.BodyLen, MaxBodyLen)
	}
	flags, err := PackFlags(h.IsDup, h.QoS, h.Compress, h.Codec)
	if err != nil {
		return buf, err
	}

	buf[0] = MagicByte
	buf[1] = (ver << 4) | (h.ExtLen & 0x0F)
	buf[2] = flags
	buf[3] = byte(h.Cmd)
	binary.BigEndian.PutUint32(buf[4:8], h.BodyLen)
	binary.BigEndian.PutUint64(buf[8:16], h.SeqID)
	return buf, nil
}

// DecodeHeader parses and validates a 16-byte fixed NeoPush header.
func DecodeHeader(raw []byte) (Header, error) {
	if len(raw) < HeaderSize {
		return Header{}, fmt.Errorf("%w: header len %d < %d", ErrTruncatedFrame, len(raw), HeaderSize)
	}
	if raw[0] != MagicByte {
		return Header{}, fmt.Errorf("%w: got 0x%02x", ErrInvalidMagic, raw[0])
	}
	ver := raw[1] >> 4
	if ver != ProtocolVersion {
		return Header{}, fmt.Errorf("%w: %d", ErrUnsupportedVersion, ver)
	}
	extLen := raw[1] & 0x0F
	isDup, qos, compress, codec, err := UnpackFlags(raw[2])
	if err != nil {
		return Header{}, err
	}
	cmd := Command(raw[3])
	if !ValidCommand(cmd) {
		return Header{}, fmt.Errorf("%w: 0x%02x", ErrUnknownCommand, byte(cmd))
	}
	bodyLen := binary.BigEndian.Uint32(raw[4:8])
	if bodyLen > MaxBodyLen {
		return Header{}, fmt.Errorf("%w: %d > %d", ErrBodyTooLarge, bodyLen, MaxBodyLen)
	}
	seqID := binary.BigEndian.Uint64(raw[8:16])

	return Header{
		Version:  ver,
		ExtLen:   extLen,
		IsDup:    isDup,
		QoS:      qos,
		Compress: compress,
		Codec:    codec,
		Cmd:      cmd,
		BodyLen:  bodyLen,
		SeqID:    seqID,
	}, nil
}

// EncodeFrame compresses (if requested) and serializes a Frame to wire bytes.
func EncodeFrame(f Frame) ([]byte, error) {
	if len(f.Ext)%4 != 0 || len(f.Ext)/4 > 0x0F {
		return nil, fmt.Errorf("%w: byte len %d", ErrInvalidExtHeader, len(f.Ext))
	}
	if len(f.Body) > MaxDecompressedLen {
		return nil, fmt.Errorf("%w: %d > %d", ErrDecompressedTooLarge, len(f.Body), MaxDecompressedLen)
	}

	wireBody, err := compressBody(f.Header.Compress, f.Body)
	if err != nil {
		return nil, err
	}
	if uint64(len(wireBody)) > uint64(MaxBodyLen) {
		return nil, fmt.Errorf("%w: %d > %d", ErrBodyTooLarge, len(wireBody), MaxBodyLen)
	}

	h := f.Header
	if h.Version == 0 {
		h.Version = ProtocolVersion
	}
	h.ExtLen = byte(len(f.Ext) / 4)
	h.BodyLen = uint32(len(wireBody))

	hdrBytes, err := EncodeHeader(h)
	if err != nil {
		return nil, err
	}

	out := make([]byte, 0, HeaderSize+len(f.Ext)+len(wireBody))
	out = append(out, hdrBytes[:]...)
	out = append(out, f.Ext...)
	out = append(out, wireBody...)
	return out, nil
}

// DecodeFrame validates, parses, and decompresses a complete wire frame.
func DecodeFrame(raw []byte) (Frame, error) {
	hdr, err := DecodeHeader(raw)
	if err != nil {
		return Frame{}, err
	}
	extBytes := int(hdr.ExtLen) * 4
	totalLen := HeaderSize + extBytes + int(hdr.BodyLen)
	if len(raw) < totalLen {
		return Frame{}, fmt.Errorf("%w: have %d bytes, need %d", ErrTruncatedFrame, len(raw), totalLen)
	}

	var ext []byte
	if extBytes > 0 {
		ext = append([]byte(nil), raw[HeaderSize:HeaderSize+extBytes]...)
	}
	wireBody := raw[HeaderSize+extBytes : totalLen]
	body, err := decompressBody(hdr.Compress, wireBody)
	if err != nil {
		return Frame{}, err
	}
	return Frame{
		Header: hdr,
		Ext:    ext,
		Body:   body,
	}, nil
}

// ReadFrame reads a single NeoPush binary frame from r, enforcing both raw and decompressed size limits.
func ReadFrame(r io.Reader) (Frame, error) {
	var hdrBuf [HeaderSize]byte
	if _, err := io.ReadFull(r, hdrBuf[:]); err != nil {
		return Frame{}, err
	}
	hdr, err := DecodeHeader(hdrBuf[:])
	if err != nil {
		return Frame{}, err
	}
	extBytes := int(hdr.ExtLen) * 4
	var ext []byte
	if extBytes > 0 {
		ext = make([]byte, extBytes)
		if _, err := io.ReadFull(r, ext); err != nil {
			return Frame{}, fmt.Errorf("%w: read ext header: %w", ErrTruncatedFrame, err)
		}
	}
	var wireBody []byte
	if hdr.BodyLen > 0 {
		wireBody = make([]byte, hdr.BodyLen)
		if _, err := io.ReadFull(r, wireBody); err != nil {
			return Frame{}, fmt.Errorf("%w: read body: %w", ErrTruncatedFrame, err)
		}
	}
	body, err := decompressBody(hdr.Compress, wireBody)
	if err != nil {
		return Frame{}, err
	}
	return Frame{
		Header: hdr,
		Ext:    ext,
		Body:   body,
	}, nil
}

// WriteFrame encodes and writes a single NeoPush binary frame to w.
func WriteFrame(w io.Writer, f Frame) error {
	raw, err := EncodeFrame(f)
	if err != nil {
		return err
	}
	_, err = w.Write(raw)
	return err
}

func compressBody(alg Compression, plain []byte) ([]byte, error) {
	if len(plain) == 0 || alg == CompressNone {
		return plain, nil
	}
	switch alg {
	case CompressLZ4:
		var buf bytes.Buffer
		lw := lz4.NewWriter(&buf)
		if _, err := lw.Write(plain); err != nil {
			return nil, fmt.Errorf("protocol: lz4 compress: %w", err)
		}
		if err := lw.Close(); err != nil {
			return nil, fmt.Errorf("protocol: lz4 close: %w", err)
		}
		return buf.Bytes(), nil
	case CompressZstd:
		enc, err := getZstdEncoder()
		if err != nil {
			return nil, fmt.Errorf("protocol: init zstd encoder: %w", err)
		}
		return enc.EncodeAll(plain, make([]byte, 0, len(plain))), nil
	default:
		return nil, fmt.Errorf("%w: compress=%d", ErrInvalidFlags, alg)
	}
}

func decompressBody(alg Compression, wire []byte) ([]byte, error) {
	if len(wire) == 0 || alg == CompressNone {
		if len(wire) > MaxDecompressedLen {
			return nil, fmt.Errorf("%w: %d > %d", ErrDecompressedTooLarge, len(wire), MaxDecompressedLen)
		}
		return append([]byte(nil), wire...), nil
	}
	switch alg {
	case CompressLZ4:
		lr := lz4.NewReader(bytes.NewReader(wire))
		return readBounded(lr, MaxDecompressedLen)
	case CompressZstd:
		dec, err := borrowZstdDecoder()
		if err != nil {
			return nil, fmt.Errorf("protocol: init zstd decoder: %w", err)
		}
		defer releaseZstdDecoder(dec)
		if err := dec.Reset(bytes.NewReader(wire)); err != nil {
			return nil, fmt.Errorf("protocol: zstd reset: %w", err)
		}
		return readBounded(dec, MaxDecompressedLen)
	default:
		return nil, fmt.Errorf("%w: compress=%d", ErrInvalidFlags, alg)
	}
}

// readBounded reads up to limit bytes and returns ErrDecompressedTooLarge if more data exists.
func readBounded(r io.Reader, limit int) ([]byte, error) {
	limited := io.LimitReader(r, int64(limit)+1)
	out, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("protocol: decompress: %w", err)
	}
	if len(out) > limit {
		return nil, fmt.Errorf("%w: exceeds %d bytes", ErrDecompressedTooLarge, limit)
	}
	return out, nil
}
