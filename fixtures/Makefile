# Deterministic synthetic fixtures. Regenerate with `make fixtures` from the
# repo root. PCM16 mono 16 kHz, the framework's baseline format (design §21).
FFMPEG ?= ffmpeg
FLAGS  := -y -loglevel error -f lavfi
FMT    := -ac 1 -ar 16000 -c:a pcm_s16le

FIXTURES := utterance-400ms.wav utterance-300ms.wav utterance-1s.wav cough.wav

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

# Real speech, generated with Piper (https://github.com/OHF-Voice/piper1-gpl)
# and the en_US-ljspeech-high voice: trained from scratch on the LJ Speech
# dataset, which is public domain, so the audio can ship under this
# repository's licence. Committed, so tests need no TTS: regenerate with
# `make -C fixtures speech` after
#
#   pip install piper-tts      # 1.9.0 used
#   curl -LO https://huggingface.co/rhasspy/piper-voices/resolve/main/en/en_US/ljspeech/high/en_US-ljspeech-high.onnx
#   curl -LO https://huggingface.co/rhasspy/piper-voices/resolve/main/en/en_US/ljspeech/high/en_US-ljspeech-high.onnx.json
#
# Zero noise makes Piper deterministic: the same text gives the same
# bytes. Silence at both ends is trimmed, so a fixture ends when the
# speech does (latency is measured from the end of the user's audio).
# TEXT is in single quotes in the shell: write ' as '\''.
PIPER ?= piper
VOICE ?= en_US-ljspeech-high.onnx
PIPER_FLAGS := --noise-scale 0 --noise-w-scale 0
TRIM := silenceremove=start_periods=1:start_threshold=-50dB,areverse,silenceremove=start_periods=1:start_threshold=-50dB,areverse
SPEAK = printf '%s\n' '$(TEXT)' | $(PIPER) -m $(VOICE) $(PIPER_FLAGS) -f $@.raw.wav 2>/dev/null && \
	$(FFMPEG) -y -loglevel error -i $@.raw.wav -af "$(TRIM)" $(FMT) $@ && rm -f $@.raw.wav

SPEECH := transfer-request.wav history-sf.wav weather-sf.wav actually-new-york.wav \
	thanks-thats-all.wav pause-in-turn.wav uh-huh.wav book-dentist.wav change-to-3pm.wav \
	yes-please.wav callback-request.wav
speech: $(SPEECH)
.PHONY: speech

# Reference transcript: scenarios/golden/basic-asr.yaml. Spelled out:
# Piper reads "$$1,520.35" as "dollar one thousand…".
transfer-request.wav: TEXT = Transfer 1,520 dollars and 35 cents to account 4 9 3 8 1 7.
# The agent goldens (design §8 example).
history-sf.wav: TEXT = Tell me about the history of San Francisco.
weather-sf.wav: TEXT = What is the weather like in San Francisco today?
actually-new-york.wav: TEXT = Actually, make that New York instead.
# Closing reply for the conversation-correction scenario (scenarios/real/).
# A full stop, not a comma: "Thanks, that is all." comes out as "Sykes bat
# is all" (gpt-4o-transcribe, 2026-12-08).
thanks-thats-all.wav: TEXT = Thanks. That is all.
# A backchannel for the turn-taking scenarios: the agent should keep
# talking through it (benchmark B3). Transcribed alone it reads "Aha."
# (the old macOS voice: "Haha."); an agent should hear a backchannel.
uh-huh.wav: TEXT = Uh-huh.
# The spoken booking dialog for scenarios/real/booking-voice.yaml
# (benchmark B4): the request, the correction and the confirmation.
book-dentist.wav: TEXT = Please book a dentist appointment on September 25th, 2026, at 4 PM.
change-to-3pm.wav: TEXT = Actually, change the time to 3 PM.
yes-please.wav: TEXT = Yes, please.
# Spoken details for the hearing scenarios (benchmark B5): a name, a phone
# number, a date and an amount, captured through a tool call in clean,
# phone and noisy audio.
callback-request.wav: TEXT = Hi, this is Emily Carter. Please set up a callback to 4 1 5, 5 5 5, 0 1 8 7, on March 3rd, 2027, about my refund of 86 dollars and 40 cents.

transfer-request.wav history-sf.wav weather-sf.wav actually-new-york.wav thanks-thats-all.wav \
uh-huh.wav book-dentist.wav change-to-3pm.wav yes-please.wav callback-request.wav:
	$(SPEAK)

# A turn with a 1 s pause in the middle, for pause-in-turn: an agent that
# answers during the pause has cut the user off (benchmark B2).
pause-a.wav: TEXT = I'\''d like to book a table
pause-b.wav: TEXT = for four people at seven.
pause-a.wav pause-b.wav:
	$(SPEAK)
pause-in-turn.wav: pause-a.wav pause-b.wav
	$(FFMPEG) -y -loglevel error -i pause-a.wav -f lavfi -t 1 -i "anullsrc=r=16000:cl=mono" -i pause-b.wav \
		-filter_complex "[0:a][1:a][2:a]concat=n=3:v=0:a=1" $(FMT) $@
	rm -f pause-a.wav pause-b.wav

# 300 ms of pink noise with a fast attack and decay, about as loud as
# speech: a cough or a bump, not a word. Deterministic (seeded).
cough.wav:
	$(FFMPEG) $(FLAGS) -i "anoisesrc=color=pink:seed=7:amplitude=1.0:duration=0.3:sample_rate=16000" -af "afade=t=in:d=0.03,afade=t=out:st=0.12:d=0.18" $(FMT) $@
