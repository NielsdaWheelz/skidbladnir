# ordinary files from jarvis

the registered jarvis tools `agent.send` and `agent.delegate` reject attachment ids before calling skid. a jarvis user can attach a file to a custom question answer. an ordinary file prompt currently requires skid’s terminal, android composer or `skid send --file PATH`.

a detached check on jarvis `4d11d1c2` observed `extra_forbidden` on both ordinary tools. omitting the field passed their input validation. the question tool accepted the same id. the common subprocess can already call skid with a selected local file.

resolve this in jarvis by carrying its selected uploads through ordinary send and delegate, including an attachment-only message. prove signed-provider reads after deleting the original local selection and observing a lost send under the original action id. the macbook receipts are under `managed-session-parity/ordinary-generic-files/jarvis-public-schema`.
