"""Tests for tools/wirediff.py. Run: cd tools && python3 -m unittest -q wirediff_test"""
import io
import unittest

import wirediff


class Flatten(unittest.TestCase):
    def test_nested_objects_and_lists(self):
        self.assertEqual(wirediff.flatten({"a": 1, "b": {"c": None, "d": [1, {"e": 2}]}}),
                         {"a": 1, "b.c": None, "b.d[0]": 1, "b.d[1].e": 2})

    def test_empty_containers_are_values(self):
        self.assertEqual(wirediff.flatten({"a": [], "b": {}}), {"a": [], "b": {}})


class Messages(unittest.TestCase):
    def test_wire_lines_key_by_topic(self):
        got = wirediff.messages(io.StringIO('t/a {"x":1}\nt/b {"y":2}\nt/a {"x":3}\n'))
        self.assertEqual(got, {"t/a": [{"x": 1}, {"x": 3}], "t/b": [{"y": 2}]})

    def test_json_lines_key_by_type(self):
        got = wirediff.messages(io.StringIO('{"type":"state","n":1}\n{"type":"draw","n":2}\n'))
        self.assertEqual(got, {"state": [{"type": "state", "n": 1}],
                               "draw": [{"type": "draw", "n": 2}]})

    def test_blank_lines_ignored(self):
        self.assertEqual(wirediff.messages(io.StringIO('\nt {"a":1}\n\n')), {"t": [{"a": 1}]})


class Compare(unittest.TestCase):
    def test_identical_is_empty(self):
        a = {"t": [{"x": 1}]}
        self.assertEqual(wirediff.compare(a, a), ({}, {}))

    def test_counts_differing_paths_per_topic(self):
        a = {"tank/l": [{"ua": 17, "c": 1}, {"ua": 17, "c": 2}], "sys": [{"amb": None}]}
        b = {"tank/l": [{"ua": 4, "c": 1}, {"ua": 4, "c": 2}], "sys": [{"amb": 20.5}]}
        paths, counts = wirediff.compare(a, b)
        self.assertEqual(paths, {"tank/l:ua": 2, "sys:amb": 1})
        self.assertEqual(counts, {})

    def test_list_indexes_are_folded(self):
        a = {"s": [{"tanks": [{"ua": 1}, {"ua": 2}]}]}
        b = {"s": [{"tanks": [{"ua": 3}, {"ua": 4}]}]}
        self.assertEqual(wirediff.compare(a, b)[0], {"s:tanks[].ua": 1})  # messages, not elements

    def test_a_missing_or_added_key_is_a_difference(self):
        paths, _ = wirediff.compare({"t": [{"a": 1}]}, {"t": [{"b": 1}]})
        self.assertEqual(paths, {"t:a": 1, "t:b": 1})

    def test_message_count_differences_reported(self):
        _, counts = wirediff.compare({"t": [{}, {}], "u": [{}]}, {"t": [{}], "v": [{}]})
        self.assertEqual(counts, {"t": (2, 1), "u": (1, 0), "v": (0, 1)})


class Main(unittest.TestCase):
    def run_main(self, a, b):
        out = io.StringIO()
        code = wirediff.main([a, b], opener=lambda p: io.StringIO({"A": A, "B": B}[p]), out=out)
        return code, out.getvalue()

    def test_identical_exits_zero(self):
        out = io.StringIO()
        code = wirediff.main(["A", "A"], opener=lambda p: io.StringIO(A), out=out)
        self.assertEqual((code, out.getvalue()), (0, "identical\n"))

    def test_differences_exit_one_and_are_listed(self):
        code, text = self.run_main("A", "B")
        self.assertEqual(code, 1)
        self.assertIn("t:x  1", text)
        self.assertIn("u: 1 -> 0 messages", text)

    def run_texts(self, old, new):
        out = io.StringIO()
        code = wirediff.main(["O", "N"], opener=lambda p: io.StringIO({"O": old, "N": new}[p]), out=out)
        return code, out.getvalue()

    def test_order_across_topics_is_a_difference(self):
        # Order across topics is contract (draw_ended before the State
        # without active_draw), and pairing within a topic can't see it.
        code, text = self.run_texts('a {"x":1}\nb {"y":1}\n', 'b {"y":1}\na {"x":1}\n')
        self.assertEqual(code, 1)
        self.assertIn("same messages, different order", text)
        self.assertIn("line 1", text)

    def test_key_order_is_a_difference(self):
        code, text = self.run_texts('t {"a":1,"b":2}\n', 't {"b":2,"a":1}\n')
        self.assertEqual(code, 1)
        self.assertIn("line 1", text)

    def test_blank_lines_alone_are_no_difference(self):
        code, text = self.run_texts('t {"a":1}\n', '\nt {"a":1}\n\n')
        self.assertEqual((code, text), (0, "identical\n"))


A = 't {"x":1}\nu {"y":1}\n'
B = 't {"x":2}\n'

if __name__ == "__main__":
    unittest.main()
