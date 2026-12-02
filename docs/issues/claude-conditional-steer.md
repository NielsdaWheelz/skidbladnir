# claude steering can land in the next turn

claude code 2.1.334 can accept a message while one turn is running and start it on the next. the python agent sdk 0.2.130 exposes no expected turn on streamed input. in the macbook duplicate-steer fixture, the first message appeared in the active turn. claude queued the second identical message and ran it as its own turn after the original finished.

the owner approved best-effort steering. skid checks the observed turn before contacting claude. after contact, the receipt can bind either outcome to the actual turn and item. when the message lands in a later turn, the client says “sent as the next turn.”

close after the managed worker proves both outcomes with the original action uuids, each sent once. a late observation must settle the existing receipt without repeating the input. [claude agent sdk](https://code.claude.com/docs/en/agent-sdk/python)
