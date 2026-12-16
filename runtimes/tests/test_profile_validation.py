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

    def test_core_dimensions_must_be_plain_bounded_integers(self):
        # True and 1.0 compare equal to 1 in Python, so only the type check stops them.
        for kind in ('qwen3', 'phi3'):
            for field in ('hidden_size', 'num_hidden_layers', 'intermediate_size',
                          'num_attention_heads', 'num_key_value_heads', 'vocab_size'):
                for value in (0, 1_000_001, True, 64.0, '64', None):
                    with self.subTest(kind=kind, field=field, value=value):
                        self.assert_rejected(kind, 'integer outside approved bounds', **{field: value})

    def test_grouped_query_heads_must_divide_attention_heads(self):
        for kind in ('qwen3', 'phi3'):
            with self.subTest(kind=kind):
                self.assert_rejected(kind, 'grouped-query attention', num_key_value_heads=3)
                # More KV heads than attention heads cannot divide them either.
                self.assert_rejected(kind, 'grouped-query attention', num_key_value_heads=8)
                validate_config(kind, config(kind, num_key_value_heads=4))
                validate_config(kind, config(kind, num_key_value_heads=1))

    def test_context_length_has_an_inclusive_4608_floor(self):
        for kind in ('qwen3', 'phi3'):
            with self.subTest(kind=kind):
                validate_config(kind, config(kind, max_position_embeddings=4608))
                for value in (4607, 1_000_001, 8192.0, None):
                    with self.subTest(value=value):
                        self.assert_rejected(kind, 'integer outside approved bounds',
                                             max_position_embeddings=value)

    def test_normalization_and_rotary_base_must_be_positive_finite_numbers(self):
        for kind in ('qwen3', 'phi3'):
            for field in ('rms_norm_eps', 'rope_theta'):
                for value in (0, -1e-5, float('inf'), float('nan'), True, '1e-5', None):
                    with self.subTest(kind=kind, field=field, value=value):
                        self.assert_rejected(kind, 'invalid normalization or rotary', **{field: value})

    def test_phi_longrope_must_have_exactly_the_reviewed_shape(self):
        good = config('phi3')['rope_scaling']
        for rope in ({**good, 'type': 'su'}, {**good, 'factor': 2.0},
                     {'type': 'longrope', 'short_factor': good['short_factor']},
                     ['longrope'], 'longrope'):
            with self.subTest(rope=rope):
                self.assert_rejected('phi3', 'only reviewed Phi longrope', rope_scaling=rope)

    def test_phi_longrope_factors_match_rotary_half_dimensions(self):
        # tiny_config: 64 hidden / 4 heads * 0.75 = 12 rotary dimensions, so 6 factors.
        good = config('phi3')['rope_scaling']
        for key in ('short_factor', 'long_factor'):
            for values in ([1.0] * 5, [1.0] * 7, [1.0] * 5 + [0], [1.0] * 5 + [-1.0],
                           [1.0] * 5 + [float('nan')], [1.0] * 5 + [True],
                           [1.0] * 5 + ['1.0'], {'0': 1.0}, None):
                with self.subTest(key=key, values=values):
                    self.assert_rejected('phi3', 'invalid Phi longrope factors',
                                         rope_scaling={**good, key: values})
        # Integer factors are valid positive finite numbers.
        validate_config('phi3', config('phi3', rope_scaling={**good, 'long_factor': [2] * 6}))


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
