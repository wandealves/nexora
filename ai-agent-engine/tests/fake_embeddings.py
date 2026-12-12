"""Embeddings determinísticos para testes: saco de palavras em 1024 dimensões.

Textos com palavras em comum ficam próximos (cosseno), o que basta para
testar a busca de memórias sem baixar um modelo.
"""

import hashlib
import math
import re

DIMENSIONS = 1024


def fake_vector(text: str) -> list[float]:
    v = [0.0] * DIMENSIONS
    for word in re.findall(r"\w+", text.lower()):
        v[int(hashlib.sha256(word.encode()).hexdigest(), 16) % DIMENSIONS] += 1.0
    norm = math.sqrt(sum(x * x for x in v)) or 1.0
    return [x / norm for x in v]
