package rtsp

import (
	"testing"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/pion/rtp"
)

func TestTrackStaysContinuousAcrossPublishers(t *testing.T) {
	first, second := &gortsplib.ServerSession{}, &gortsplib.ServerSession{}
	tr := &track{clockRate: 90000}
	start := time.Unix(1000, 0)
	packet := func(seq uint16, ts uint32) *rtp.Packet {
		return &rtp.Packet{Header: rtp.Header{SequenceNumber: seq, Timestamp: ts}}
	}

	tr.rewrite(first, packet(65535, 3000), start)
	// The successor starts from unrelated numbers 40 ms later.
	in := packet(500, 9_000_000)
	got := tr.rewrite(second, in, start.Add(40*time.Millisecond))
	if got.SequenceNumber != 0 || got.Timestamp != 3000+3600 {
		t.Fatalf("handover: seq=%d ts=%d", got.SequenceNumber, got.Timestamp)
	}
	got = tr.rewrite(second, packet(501, 9_003_000), start.Add(73*time.Millisecond))
	if got.SequenceNumber != 1 || got.Timestamp != 3000+3600+3000 {
		t.Fatalf("after handover: seq=%d ts=%d", got.SequenceNumber, got.Timestamp)
	}
	if in.SequenceNumber != 500 {
		t.Fatal("the incoming packet must not be modified")
	}
}
