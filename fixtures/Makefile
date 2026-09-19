# Deterministic synthetic fixtures. Regenerate with `make fixtures` from the
# repo root. PCM16 mono 16 kHz, the framework's baseline format (design §21).
FFMPEG ?= ffmpeg
FLAGS  := -y -loglevel error -f lavfi
FMT    := -ac 1 -ar 16000 -c:a pcm_s16le

FIXTURES := utterance-400ms.wav utterance-300ms.wav utterance-1s.wav

all: $(FIXTURES)

# A tone stands in for speech: the mock target's VAD is energy-based.
utterance-400ms.wav:
	$(FFMPEG) $(FLAGS) -i "sine=frequency=300:sample_rate=16000:duration=0.4" -af "volume=0.5" $(FMT) $@
utterance-300ms.wav:
	$(FFMPEG) $(FLAGS) -i "sine=frequency=320:sample_rate=16000:duration=0.3" -af "volume=0.5" $(FMT) $@
utterance-1s.wav:
	$(FFMPEG) $(FLAGS) -i "sine=frequency=280:sample_rate=16000:duration=1.0" -af "volume=0.5" $(FMT) $@

clean:
	rm -f $(FIXTURES)

# Real speech, generated once with macOS TTS and committed (CI has no
# `say`). Reference transcript: scenarios/golden/basic-asr.yaml.
speech: transfer-request.wav
transfer-request.wav:
	say -v Samantha -o transfer-request.aiff "Transfer $$1,520.35 to account 4 9 3 8 1 7."
	$(FFMPEG) $(FLAGS:-f lavfi=) -i transfer-request.aiff $(FMT) $@
	rm -f transfer-request.aiff
