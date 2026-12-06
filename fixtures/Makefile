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

# Real speech, generated once with macOS TTS and committed (CI has no
# `say`). Reference transcript: scenarios/golden/basic-asr.yaml.
# Single quotes matter: "$1" would be expanded by the shell.
speech: transfer-request.wav
transfer-request.wav:
	say -v Samantha -o transfer-request.aiff 'Transfer $$1,520.35 to account 4 9 3 8 1 7.'
	$(FFMPEG) -y -loglevel error -i transfer-request.aiff $(FMT) $@
	rm -f transfer-request.aiff

# Speech utterances for the agent goldens (design §8 example).
speech: weather-sf.wav history-sf.wav actually-new-york.wav
history-sf.wav:
	say -v Samantha -o history-sf.aiff 'Tell me about the history of San Francisco.'
	$(FFMPEG) -y -loglevel error -i history-sf.aiff $(FMT) $@
	rm -f history-sf.aiff
weather-sf.wav:
	say -v Samantha -o weather-sf.aiff 'What is the weather like in San Francisco today?'
	$(FFMPEG) -y -loglevel error -i weather-sf.aiff $(FMT) $@
	rm -f weather-sf.aiff
actually-new-york.wav:
	say -v Samantha -o actually-new-york.aiff 'Actually, make that New York instead.'
	$(FFMPEG) -y -loglevel error -i actually-new-york.aiff $(FMT) $@
	rm -f actually-new-york.aiff

# Closing reply for the conversation-correction scenario (scenarios/real/).
speech: thanks-thats-all.wav
thanks-thats-all.wav:
	say -v Samantha -o thanks-thats-all.aiff 'Thanks, that is all.'
	$(FFMPEG) -y -loglevel error -i thanks-thats-all.aiff $(FMT) $@
	rm -f thanks-thats-all.aiff

# A turn with a 1 s pause in the middle, for pause-in-turn: an agent that
# answers during the pause has cut the user off (design: benchmark B2).
speech: pause-in-turn.wav
pause-in-turn.wav:
	say -v Samantha -o pause-a.aiff "I'd like to book a table"
	say -v Samantha -o pause-b.aiff 'for four people at seven.'
	$(FFMPEG) -y -loglevel error -i pause-a.aiff -f lavfi -t 1 -i "anullsrc=r=22050:cl=mono" -i pause-b.aiff \
		-filter_complex "[0:a][1:a][2:a]concat=n=3:v=0:a=1" $(FMT) $@
	rm -f pause-a.aiff pause-b.aiff

# A backchannel and a non-speech sound for the turn-taking scenarios:
# the agent should keep talking through both (benchmark B3).
speech: uh-huh.wav
uh-huh.wav:
	say -v Samantha -o uh-huh.aiff 'Uh-huh.'
	$(FFMPEG) -y -loglevel error -i uh-huh.aiff -af "silenceremove=start_periods=1:start_threshold=-50dB,areverse,silenceremove=start_periods=1:start_threshold=-50dB,areverse" $(FMT) $@
	rm -f uh-huh.aiff

# 300 ms of pink noise with a fast attack and decay, about as loud as
# speech: a cough or a bump, not a word. Deterministic (seeded).
cough.wav:
	$(FFMPEG) $(FLAGS) -i "anoisesrc=color=pink:seed=7:amplitude=1.0:duration=0.3:sample_rate=16000" -af "afade=t=in:d=0.03,afade=t=out:st=0.12:d=0.18" $(FMT) $@

# The spoken booking dialog for scenarios/real/booking-voice.yaml
# (benchmark B4): the request, the correction and the confirmation.
speech: book-dentist.wav change-to-3pm.wav yes-please.wav
book-dentist.wav:
	say -v Samantha -o book-dentist.aiff 'Please book a dentist appointment on September 25th, 2026, at 4 PM.'
	$(FFMPEG) -y -loglevel error -i book-dentist.aiff $(FMT) $@
	rm -f book-dentist.aiff
change-to-3pm.wav:
	say -v Samantha -o change-to-3pm.aiff 'Actually, change the time to 3 PM.'
	$(FFMPEG) -y -loglevel error -i change-to-3pm.aiff $(FMT) $@
	rm -f change-to-3pm.aiff
yes-please.wav:
	say -v Samantha -o yes-please.aiff 'Yes, please.'
	$(FFMPEG) -y -loglevel error -i yes-please.aiff $(FMT) $@
	rm -f yes-please.aiff

# Spoken details for the hearing scenarios (benchmark B5): a name, a phone
# number, a date and an amount, captured through a tool call in clean,
# phone and noisy audio.
speech: callback-request.wav
callback-request.wav:
	say -v Samantha -o callback-request.aiff 'Hi, this is Emily Carter. Please set up a callback to 4 1 5, 5 5 5, 0 1 8 7, on March 3rd, 2027, about my refund of 86 dollars and 40 cents.'
	$(FFMPEG) -y -loglevel error -i callback-request.aiff $(FMT) $@
	rm -f callback-request.aiff
