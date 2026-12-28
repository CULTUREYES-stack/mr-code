"""Makes internal/tools/meaning.bin, the word vectors behind search by meaning.

From huggingface.co/minishlab/potion-code-16M-v2 at revision
e9d2a44ca6a05ac6685f3b23709ea57eb7352d5b, files model.safetensors and
tokenizer.json:

    python3 scripts/meaning.py <model folder> internal/tools/meaning.bin

The file holds the words, then one scale for each word and its 256 numbers at
half a byte each.
"""
import json
import struct
import sys

folder, out = sys.argv[1:3]
with open(folder + "/model.safetensors", "rb") as f:
    size = struct.unpack("<Q", f.read(8))[0]
    table = json.loads(f.read(size))["embeddings"]
    rows, columns = table["shape"]
    numbers = f.read()
assert table["dtype"] == "F16" and table["data_offsets"] == [0, rows * columns * 2]
assert columns % 2 == 0
words = [None] * rows
with open(folder + "/tokenizer.json") as f:
    for word, row in json.load(f)["model"]["vocab"].items():
        words[row] = word
assert all(word and "\n" not in word for word in words)
scales, packed = [], bytearray()
for row in range(rows):
    values = struct.unpack_from("<%de" % columns, numbers, row * columns * 2)
    most = max(map(abs, values)) or 1.0
    scales.append(most / 7)
    half = [round(value * 7 / most) + 8 for value in values]
    packed += bytes(half[i] << 4 | half[i + 1] for i in range(0, columns, 2))
text = "\n".join(words).encode()
with open(out, "wb") as f:
    f.write(struct.pack("<III", rows, columns, len(text)) + text)
    f.write(struct.pack("<%df" % rows, *scales) + bytes(packed))
