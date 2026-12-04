"""Produce a repeatable, non-silent microphone recording for Chrome/CEF."""
import math
import struct
import sys
import wave


def write_microphone(destination):
    with wave.open(str(destination), "wb") as wav:
        wav.setparams((1, 2, 48_000, 0, "NONE", "not compressed"))
        wav.writeframes(b"".join(
            struct.pack("<h", int(10_000 * math.sin(math.tau * 220 * sample / 48_000)))
            for sample in range(48_000)
        ))


if __name__ == "__main__":
    write_microphone(sys.argv[1])
