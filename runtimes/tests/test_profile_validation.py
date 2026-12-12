"""Direct tests for each validate_config/format_prompt rejection branch.

test_profiles.py drives most of these through full manifest pinning and only
asserts that *some* Rejected is raised. These call the profile functions
directly and pin the message, so a config that should be refused for one
reason cannot pass the test by tripping an earlier, unrelated check.
No model downloads or MLX required.
"""
import unittest

from test_profiles import tiny_config
from nexal_mlx.profiles import encode_prompt, format_prompt, validate_config
from nexal_mlx.security import Rejected


def config(kind, **changes):
    c = tiny_config(kind)
    c.update(changes)
    return c


class ValidateConfigTests(unittest.TestCase):
    def assert_rejected(self, kind, message, **changes):
        with self.assertRaisesRegex(Rejected, message):
            validate_config(kind, config(kind, **changes))

    def test_baselines_are_valid(self):
        for kind in ('qwen3', 'phi3'):
            with self.subTest(kind=kind):
                validate_config(kind, config(kind))

    def test_model_type_must_match_manifest(self):
        with self.assertRaisesRegex(Rejected, 'architecture differs'):
            validate_config('qwen3', config('phi3'))

    def test_llama_keeps_legacy_profile_without_structural_checks(self):
        # Only model_type is compared; the remaining fields are not reviewed.
        validate_config('llama', {'model_type': 'llama', 'hidden_act': 'gelu'})

    def test_activation_bias_and_sliding_window_rejected(self):
        for kind in ('qwen3', 'phi3'):
            for field, value in (('hidden_act', 'gelu'), ('attention_bias', True),
                                 ('mlp_bias', True), ('lm_head_bias', True),
                                 ('use_sliding_window', True),
                                 ('attention_bias', None)):  # Only literal False passes.
                with self.subTest(kind=kind, field=field, value=value):
                    self.assert_rejected(kind, 'unsupported activation', **{field: value})

    def test_architectures_must_be_the_reviewed_class(self):
        for kind, good in (('qwen3', 'Qwen3ForCausalLM'), ('phi3', 'Phi3ForCausalLM')):
            with self.subTest(kind=kind):
                validate_config(kind, config(kind, architectures=[good]))
                for bad in (['LlamaForCausalLM'], [good, good], good, []):
                    with self.subTest(bad=bad):
                        self.assert_rejected(kind, 'unsupported model class', architectures=bad)

    def test_embedding_layout_must_be_explicit_bool(self):
        for kind in ('qwen3', 'phi3'):
            for value in (None, 1, 'true'):
                with self.subTest(kind=kind, value=value):
                    self.assert_rejected(kind, 'explicit embedding layout', tie_word_embeddings=value)

    def test_qwen_head_dim_and_rope_scaling(self):
        self.assert_rejected('qwen3', 'Qwen rotary dimensions', head_dim=15)
        self.assert_rejected('qwen3', 'integer outside approved bounds', head_dim=1)
        self.assert_rejected('qwen3', 'extended rotary scaling', rope_scaling={'type': 'yarn'})
        # An empty dict is still an explicit scaling request, not "absent".
        self.assert_rejected('qwen3', 'extended rotary scaling', rope_scaling={})

    def test_phi_attention_and_partial_rotary_dimensions(self):
        self.assert_rejected('phi3', 'Phi attention dimensions', hidden_size=66)
        for factor in (0, -0.5, 1.5, True, '0.75', None):
            with self.subTest(factor=factor):
                self.assert_rejected('phi3', 'partial rotary factor', partial_rotary_factor=factor)
        # 64 / 4 heads = 16 per head; 16 * 0.3 = 4.8 is not a whole dimension count.
        self.assert_rejected('phi3', 'partial rotary dimensions', partial_rotary_factor=0.3)
        # 16 * 0.0625 = 1, below the two-dimension minimum.
        self.assert_rejected('phi3', 'partial rotary dimensions', partial_rotary_factor=0.0625)

    def test_phi_longrope_original_context_bound(self):
        self.assert_rejected('phi3', 'integer outside approved bounds',
                             original_max_position_embeddings=8193)
        self.assert_rejected('phi3', 'integer outside approved bounds',
                             original_max_position_embeddings=None)


class FormatPromptTests(unittest.TestCase):
    def test_unknown_profile_rejected(self):
        with self.assertRaisesRegex(Rejected, 'unsupported chat profile'):
            format_prompt('gpt2', 'hello')

    def test_llama_passes_raw_text_through_encode(self):
        calls = []

        class Tokenizer:
            def encode(self, text, **kwargs):
                calls.append((text, kwargs))
                return [1, 2]

        # The legacy profile neither wraps the prompt nor checks chat markers.
        self.assertEqual(encode_prompt('llama', Tokenizer(), 'raw <|x|>'), [1, 2])
        self.assertEqual(calls, [('raw <|x|>', {})])


if __name__ == '__main__':
    unittest.main()
