package protocol

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
	"github.com/pierrec/lz4/v4"
)

func TestFrameRoundTripCompressionAndExtHeader(t *testing.T) {
	t.Parallel()

	payload := []byte(strings.Repeat(`{"title":"NeoPush","body":"hello world"}`, 20))
	cases := []struct {
		name     string
		compress Compression
		codec    Codec
		qos      QoS
		isDup    bool
		ext      []byte
		cmd      Command
	}{
		{name: "none_proto", compress: CompressNone, codec: CodecProto, qos: QoS1, cmd: CmdPush},
		{name: "lz4_json_dup", compress: CompressLZ4, codec: CodecJSON, qos: QoS1, isDup: true, cmd: CmdPush},
		{name: "zstd_proto_ext", compress: CompressZstd, codec: CodecProto, qos: QoS0, ext: []byte{1, 2, 3, 4, 5, 6, 7, 8}, cmd: CmdSyncResp},
		{name: "ping_empty", compress: CompressNone, codec: CodecProto, qos: QoS0, cmd: CmdPing},
		{name: "revoke", compress: CompressZstd, codec: CodecProto, qos: QoS1, cmd: CmdRevoke},
		{name: "receipt", compress: CompressNone, codec: CodecJSON, qos: QoS0, cmd: CmdReceipt},
		{name: "error", compress: CompressNone, codec: CodecProto, qos: QoS0, cmd: CmdError},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			body := payload
			if tc.cmd == CmdPing {
				body = nil
			}
			in := Frame{
				Header: Header{
					Version:  ProtocolVersion,
					IsDup:    tc.isDup,
					QoS:      tc.qos,
					Compress: tc.compress,
					Codec:    tc.codec,
					Cmd:      tc.cmd,
					SeqID:    987654321,
				},
				Ext:  tc.ext,
				Body: body,
			}

			raw, err := EncodeFrame(in)
			if err != nil {
				t.Fatalf("EncodeFrame failed: %v", err)
			}

			out, err := DecodeFrame(raw)
			if err != nil {
				t.Fatalf("DecodeFrame failed: %v", err)
			}
			if out.Header.Cmd != tc.cmd || out.Header.QoS != tc.qos || out.Header.IsDup != tc.isDup ||
				out.Header.Compress != tc.compress || out.Header.Codec != tc.codec || out.Header.SeqID != 987654321 {
				t.Fatalf("header mismatch: got %+v", out.Header)
			}
			if !bytes.Equal(out.Ext, tc.ext) {
				t.Fatalf("ext mismatch: got %x want %x", out.Ext, tc.ext)
			}
			if !bytes.Equal(out.Body, body) {
				t.Fatalf("body mismatch: len got %d want %d", len(out.Body), len(body))
			}

			// Also verify ReadFrame streaming path.
			streamOut, err := ReadFrame(bytes.NewReader(raw))
			if err != nil {
				t.Fatalf("ReadFrame failed: %v", err)
			}
			if !bytes.Equal(streamOut.Body, body) {
				t.Fatalf("stream body mismatch")
			}
		})
	}
}

func TestHeaderValidationRejectsMalformedInput(t *testing.T) {
	t.Parallel()

	base, err := EncodeFrame(Frame{
		Header: Header{Cmd: CmdPing, SeqID: 1},
	})
	if err != nil {
		t.Fatalf("EncodeFrame failed: %v", err)
	}

	tests := []struct {
		name   string
		mutate func([]byte)
		want   error
	}{
		{
			name:   "bad_magic",
			mutate: func(b []byte) { b[0] = 0xAA },
			want:   ErrInvalidMagic,
		},
		{
			name:   "bad_version",
			mutate: func(b []byte) { b[1] = 0x20 },
			want:   ErrUnsupportedVersion,
		},
		{
			name:   "reserved_bit7_set",
			mutate: func(b []byte) { b[2] |= 0x80 },
			want:   ErrInvalidFlags,
		},
		{
			name:   "invalid_qos_2",
			mutate: func(b []byte) { b[2] = 0x20 },
			want:   ErrInvalidFlags,
		},
		{
			name:   "invalid_compress_3",
			mutate: func(b []byte) { b[2] = 0x0C },
			want:   ErrInvalidFlags,
		},
		{
			name:   "invalid_codec_2",
			mutate: func(b []byte) { b[2] = 0x02 },
			want:   ErrInvalidFlags,
		},
		{
			name:   "unknown_cmd",
			mutate: func(b []byte) { b[3] = 0x7F },
			want:   ErrUnknownCommand,
		},
		{
			name:   "body_exceeds_64kib",
			mutate: func(b []byte) { binary.BigEndian.PutUint32(b[4:8], MaxBodyLen+1) },
			want:   ErrBodyTooLarge,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			buf := append([]byte(nil), base...)
			tc.mutate(buf)
			if _, err := DecodeFrame(buf); !errors.Is(err, tc.want) {
				t.Fatalf("DecodeFrame error = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestDecompressionBombProtection(t *testing.T) {
	t.Parallel()

	// 512 KiB of zeroes compresses well below 64 KiB wire limit, triggering the 256 KiB decompressed cap.
	bombPlain := make([]byte, MaxDecompressedLen*2)

	t.Run("lz4_bomb", func(t *testing.T) {
		t.Parallel()
		var comp bytes.Buffer
		lw := lz4.NewWriter(&comp)
		if _, err := lw.Write(bombPlain); err != nil {
			t.Fatalf("lz4 write failed: %v", err)
		}
		if err := lw.Close(); err != nil {
			t.Fatalf("lz4 close failed: %v", err)
		}
		wire := buildRawWireFrame(CompressLZ4, comp.Bytes())
		if _, err := DecodeFrame(wire); !errors.Is(err, ErrDecompressedTooLarge) {
			t.Fatalf("DecodeFrame lz4 bomb error = %v, want ErrDecompressedTooLarge", err)
		}
	})

	t.Run("zstd_bomb", func(t *testing.T) {
		t.Parallel()
		enc, err := zstd.NewWriter(nil)
		if err != nil {
			t.Fatalf("zstd writer: %v", err)
		}
		defer enc.Close()
		comp := enc.EncodeAll(bombPlain, nil)
		wire := buildRawWireFrame(CompressZstd, comp)
		if _, err := DecodeFrame(wire); !errors.Is(err, ErrDecompressedTooLarge) {
			t.Fatalf("DecodeFrame zstd bomb error = %v, want ErrDecompressedTooLarge", err)
		}
	})
}

func buildRawWireFrame(alg Compression, wireBody []byte) []byte {
	hdr, err := EncodeHeader(Header{
		Version:  ProtocolVersion,
		QoS:      QoS1,
		Compress: alg,
		Codec:    CodecProto,
		Cmd:      CmdPush,
		BodyLen:  uint32(len(wireBody)),
		SeqID:    1,
	})
	if err != nil {
		panic(err)
	}
	return append(hdr[:], wireBody...)
}

func TestPayloadCodecsRoundTrip(t *testing.T) {
	t.Parallel()

	msg := PushMessage{
		MsgID:       1001,
		TaskID:      2002,
		InboxSeq:    33,
		Title:       "Order Shipped",
		Body:        "Your package is on the way",
		CollapseKey: "order-1001",
		DeepLink:    "app://orders/1001",
		ImageURL:    "https://cdn.example.com/pkg.png",
		Extra:       map[string]string{"order_id": "1001", "tier": "vip"},
		CreatedAtMS: 1735689600123,
		ExpireAtMS:  1735776000123,
		Source:      "web",
	}

	for _, codec := range []Codec{CodecProto, CodecJSON} {
		raw, err := MarshalPayload(codec, msg)
		if err != nil {
			t.Fatalf("MarshalPayload(%d) failed: %v", codec, err)
		}
		var decoded PushMessage
		if err := UnmarshalPayload(codec, raw, &decoded); err != nil {
			t.Fatalf("UnmarshalPayload(%d) failed: %v", codec, err)
		}
		if !reflect.DeepEqual(decoded, msg) {
			t.Fatalf("codec %d mismatch:\ngot  %+v\nwant %+v", codec, decoded, msg)
		}

		ack := PushAck{MsgIDs: []int64{1001, 1002}, MaxInboxSeq: 34}
		rawAck, err := MarshalPayload(codec, ack)
		if err != nil {
			t.Fatalf("MarshalPayload ack failed: %v", err)
		}
		var decodedAck PushAck
		if err := UnmarshalPayload(codec, rawAck, &decodedAck); err != nil {
			t.Fatalf("UnmarshalPayload ack failed: %v", err)
		}
		if !reflect.DeepEqual(decodedAck, ack) {
			t.Fatalf("ack mismatch: got %+v want %+v", decodedAck, ack)
		}

		syncResp := SyncResp{Messages: []PushMessage{msg}, HasMore: true, LatestInboxSeq: 40}
		rawSync, err := MarshalPayload(codec, syncResp)
		if err != nil {
			t.Fatalf("MarshalPayload syncResp failed: %v", err)
		}
		var decodedSync SyncResp
		if err := UnmarshalPayload(codec, rawSync, &decodedSync); err != nil {
			t.Fatalf("UnmarshalPayload syncResp failed: %v", err)
		}
		if !reflect.DeepEqual(decodedSync, syncResp) {
			t.Fatalf("syncResp mismatch: got %+v want %+v", decodedSync, syncResp)
		}

		receipt := ReceiptReport{MsgID: 1001, TaskID: 2002, EventType: "clicked", TimestampMS: 1735689605000}
		rawRec, err := MarshalPayload(codec, receipt)
		if err != nil {
			t.Fatalf("MarshalPayload receipt failed: %v", err)
		}
		var decodedRec ReceiptReport
		if err := UnmarshalPayload(codec, rawRec, &decodedRec); err != nil {
			t.Fatalf("UnmarshalPayload receipt failed: %v", err)
		}
		if !reflect.DeepEqual(decodedRec, receipt) {
			t.Fatalf("receipt mismatch: got %+v want %+v", decodedRec, receipt)
		}
	}
}

func ExampleEncodeFrame() {
	body, _ := MarshalPayload(CodecProto, RevokeNotice{MsgID: 42, Reason: "recalled"})
	raw, _ := EncodeFrame(Frame{
		Header: Header{
			Version:  ProtocolVersion,
			QoS:      QoS1,
			Compress: CompressNone,
			Codec:    CodecProto,
			Cmd:      CmdRevoke,
			SeqID:    7,
		},
		Body: body,
	})
	frame, _ := DecodeFrame(raw)
	var notice RevokeNotice
	_ = UnmarshalPayload(frame.Header.Codec, frame.Body, &notice)
	fmt.Printf("cmd=0x%02x msg_id=%d reason=%s\n", byte(frame.Header.Cmd), notice.MsgID, notice.Reason)
	// Output: cmd=0x0d msg_id=42 reason=recalled
}

func TestJSONSnowflakeIDsEncodedAsStringsAndAcceptBothForms(t *testing.T) {
	t.Parallel()

	// Value well beyond JS Number.MAX_SAFE_INTEGER (2^53 - 1 = 9007199254740991).
	const bigID int64 = 260123456789012349

	raw, err := MarshalPayload(CodecJSON, PushMessage{
		MsgID:  bigID,
		TaskID: bigID + 1,
		Title:  "BigID",
		Body:   "Precision Safe",
	})
	if err != nil {
		t.Fatalf("MarshalPayload JSON failed: %v", err)
	}
	if !bytes.Contains(raw, []byte(`"msg_id":"260123456789012349"`)) {
		t.Fatalf("expected stringified msg_id in JSON, got %s", raw)
	}
	if !bytes.Contains(raw, []byte(`"task_id":"260123456789012350"`)) {
		t.Fatalf("expected stringified task_id in JSON, got %s", raw)
	}

	var decoded PushMessage
	if err := UnmarshalPayload(CodecJSON, raw, &decoded); err != nil {
		t.Fatalf("UnmarshalPayload string IDs failed: %v", err)
	}
	if decoded.MsgID != bigID || decoded.TaskID != bigID+1 {
		t.Fatalf("decoded IDs mismatch: got (%d, %d) want (%d, %d)", decoded.MsgID, decoded.TaskID, bigID, bigID+1)
	}

	// Numeric JSON IDs remain accepted for non-JS callers.
	var fromNum AuthReq
	if err := UnmarshalPayload(CodecJSON, []byte(`{"app_id":42,"token":"t","device_id":"d1","platform":"web","locale":"en-US","timezone":"Asia/Shanghai","app_version":"1.2.3"}`), &fromNum); err != nil {
		t.Fatalf("UnmarshalPayload numeric app_id failed: %v", err)
	}
	if fromNum.AppID != 42 || fromNum.Locale != "en-US" || fromNum.Timezone != "Asia/Shanghai" || fromNum.AppVersion != "1.2.3" {
		t.Fatalf("unexpected decoded AuthReq: %+v", fromNum)
	}

	// Proto3 roundtrip preserves optional device metadata fields on AuthReq.
	protoRaw, err := MarshalPayload(CodecProto, fromNum)
	if err != nil {
		t.Fatalf("MarshalPayload proto AuthReq failed: %v", err)
	}
	var fromProto AuthReq
	if err := UnmarshalPayload(CodecProto, protoRaw, &fromProto); err != nil {
		t.Fatalf("UnmarshalPayload proto AuthReq failed: %v", err)
	}
	if !reflect.DeepEqual(fromProto, fromNum) {
		t.Fatalf("proto AuthReq roundtrip = %+v, want %+v", fromProto, fromNum)
	}
}

func TestDeviceEnvAndUpdateCodecsRoundTrip(t *testing.T) {
	t.Parallel()

	if !ValidCommand(CmdDeviceUpdateReq) || !ValidCommand(CmdDeviceUpdateResp) {
		t.Fatalf("expected 0x10 and 0x11 to be valid commands")
	}
	if ValidCommand(Command(0x12)) {
		t.Fatalf("expected 0x12 to be invalid command")
	}

	sub := []byte(`{"endpoint":"https://push.example.com/sub","keys":{"p256dh":"pk","auth":"ak"}}`)
	authReq := AuthReq{
		AppID:          260123456789012349,
		Token:          "jwt-tok",
		DeviceID:       "web-1",
		Platform:       "web",
		LastInboxSeq:   7,
		Locale:         "en-US",
		Timezone:       "UTC",
		AppVersion:     "2.0.0",
		OSName:         "macOS",
		OSVersion:      "15.2",
		BrowserName:    "Chrome",
		BrowserVersion: "131.0",
		DeviceModel:    "Mac",
		SDKVersion:     "web-1.1.0",
		UserAgent:      "Mozilla/5.0",
		EnvMeta:        map[string]string{"screen": "1440x900", "dpr": "2"},
		Vendor:         "webpush",
		PushToken:      "tok-123",
		WebPushSub:     sub,
	}
	authResp := AuthResp{OK: true, ConnID: "gw-1-1", LatestInboxSeq: 9, HeartbeatSec: 30, VAPIDPublicKey: "BPubKey"}
	dndStart, dndEnd := int16(1380), int16(420)
	updReq := DeviceUpdateReq{
		Platform:       "web",
		Vendor:         "webpush",
		PushToken:      "",
		WebPushSub:     sub,
		Locale:         "en-US",
		Timezone:       "America/Los_Angeles",
		AppVersion:     "2.0.1",
		OSName:         "macOS",
		OSVersion:      "15.2",
		BrowserName:    "Chrome",
		BrowserVersion: "131.0",
		DeviceModel:    "Mac",
		SDKVersion:     "web-1.1.0",
		UserAgent:      "Mozilla/5.0",
		EnvMeta:        map[string]string{"notification_permission": "granted"},
		DNDStartMin:    &dndStart,
		DNDEndMin:      &dndEnd,
		ClearPushToken: false,
		ClearDND:       true,
	}
	updResp := DeviceUpdateResp{OK: false, Error: "invalid vendor"}

	for _, codec := range []Codec{CodecProto, CodecJSON} {
		rawAR, err := MarshalPayload(codec, authReq)
		if err != nil {
			t.Fatalf("MarshalPayload AuthReq(%d): %v", codec, err)
		}
		var decAR AuthReq
		if err := UnmarshalPayload(codec, rawAR, &decAR); err != nil {
			t.Fatalf("UnmarshalPayload AuthReq(%d): %v", codec, err)
		}
		if !reflect.DeepEqual(decAR, authReq) {
			t.Fatalf("AuthReq codec %d mismatch:\ngot  %+v\nwant %+v", codec, decAR, authReq)
		}

		rawAS, err := MarshalPayload(codec, authResp)
		if err != nil {
			t.Fatalf("MarshalPayload AuthResp(%d): %v", codec, err)
		}
		var decAS AuthResp
		if err := UnmarshalPayload(codec, rawAS, &decAS); err != nil {
			t.Fatalf("UnmarshalPayload AuthResp(%d): %v", codec, err)
		}
		if decAS != authResp {
			t.Fatalf("AuthResp codec %d mismatch: got %+v want %+v", codec, decAS, authResp)
		}

		rawUR, err := MarshalPayload(codec, updReq)
		if err != nil {
			t.Fatalf("MarshalPayload DeviceUpdateReq(%d): %v", codec, err)
		}
		var decUR DeviceUpdateReq
		if err := UnmarshalPayload(codec, rawUR, &decUR); err != nil {
			t.Fatalf("UnmarshalPayload DeviceUpdateReq(%d): %v", codec, err)
		}
		if !reflect.DeepEqual(decUR, updReq) {
			t.Fatalf("DeviceUpdateReq codec %d mismatch:\ngot  %+v\nwant %+v", codec, decUR, updReq)
		}

		rawUS, err := MarshalPayload(codec, updResp)
		if err != nil {
			t.Fatalf("MarshalPayload DeviceUpdateResp(%d): %v", codec, err)
		}
		var decUS DeviceUpdateResp
		if err := UnmarshalPayload(codec, rawUS, &decUS); err != nil {
			t.Fatalf("UnmarshalPayload DeviceUpdateResp(%d): %v", codec, err)
		}
		if decUS != updResp {
			t.Fatalf("DeviceUpdateResp codec %d mismatch: got %+v want %+v", codec, decUS, updResp)
		}
	}
}

func TestZstdPooledDecompressionConcurrent(t *testing.T) {
	t.Parallel()

	payload := bytes.Repeat([]byte("neopush-zstd-pooled-frame-"), 128)
	raw, err := EncodeFrame(Frame{
		Header: Header{
			Version:  ProtocolVersion,
			QoS:      QoS1,
			Compress: CompressZstd,
			Codec:    CodecProto,
			Cmd:      CmdPush,
			SeqID:    99,
		},
		Body: payload,
	})
	if err != nil {
		t.Fatalf("EncodeFrame zstd failed: %v", err)
	}

	done := make(chan error, 8)
	for range 8 {
		go func() {
			for range 25 {
				f, err := DecodeFrame(raw)
				if err != nil {
					done <- err
					return
				}
				if !bytes.Equal(f.Body, payload) {
					done <- fmt.Errorf("body mismatch")
					return
				}
			}
			done <- nil
		}()
	}
	for range 8 {
		if err := <-done; err != nil {
			t.Fatalf("concurrent zstd decode failed: %v", err)
		}
	}
}
