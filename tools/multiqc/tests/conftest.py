import copy
import json
from pathlib import Path

import pytest

EXAMPLES = Path(__file__).parent / "examples"
REPOSITORY = Path(__file__).resolve().parents[3]


def load(name):
    return json.loads((EXAMPLES / f"{name}.colligo.json").read_text())


def colligo_file(path):
    if not (REPOSITORY / "go.mod").exists():
        pytest.skip("the Go source is not part of this checkout")
    return REPOSITORY / path


@pytest.fixture
def example():
    return lambda name: copy.deepcopy(load(name))
