package capture

import (
	"context"
	"net"
)

const audioPayloadType = 111

func transmitAudio(ctx context.Context, conn net.PacketConn, write func([]byte) error) error {
	packet := make([]byte, packetSize+1)
	for {
		size, _, err := conn.ReadFrom(packet)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		if size >= 12 && size <= packetSize && packet[0]>>6 == 2 && packet[1]&0x7f == audioPayloadType {
			if err := write(packet[:size]); err != nil {
				return err
			}
		}
	}
}
