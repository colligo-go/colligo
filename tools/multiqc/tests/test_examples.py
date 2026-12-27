import re

import pytest

from conftest import EXAMPLES, colligo_file

FROM_GOLDEN = ["verified", "blocking", "advisory", "source-verified", "source-link", "not-declared", "unreadable"]


@pytest.mark.parametrize("name", FROM_GOLDEN)
def test_example_is_the_current_golden_of_colligo(name):
    golden = colligo_file(f"cmd/colligo/testdata/golden/json/{name}.json")
    assert (EXAMPLES / f"{name}.colligo.json").read_bytes() == golden.read_bytes()


def test_examples_hold_no_machine_path():
    for path in EXAMPLES.glob("*.json"):
        body = path.read_text()
        assert not re.search(r'"(?:/home|/tmp|/Users|/mnt|C:\\)', body), path.name
