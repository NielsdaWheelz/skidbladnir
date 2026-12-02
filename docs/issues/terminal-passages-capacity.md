# retry after a model refuses the first question

claude can record a child question and reject it before inference. on macbook, claude haiku rejected 833,388 input bytes as `prompt_too_long`. a 43-byte query in that same thread failed again because the first input stayed in its history.

the owner chose a fresh skid child under the same parent for a revised question. the old child and its receipt remain inspectable. the saved question stays editable and must be previewed and confirmed again. this applies only to a proved capacity refusal. unknown delivery permits inspection.

close after a real refusal and an explicit shorter retry open two inspectable children under the same parent, with one input per child and no extra send after a lost acknowledgement.
