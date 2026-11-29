import 'package:fl_clash/common/app_routes.dart';
import 'package:fl_clash/common/common.dart';
import 'package:fl_clash/models/models.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  const builtIn = {'slothive-chatgpt': 'ChatGPT', 'slothive-ai': 'AI'};

  group('a lane\'s key', () {
    test('stays what the lanes named in the build were routed under', () {
      expect(slothiveKeyOf('slothive-chatgpt'), SlothiveService.chatGpt.key);
      expect(slothiveKeyOf('slothive-mail-send'), '@SLOTHIVE Mail Send');
      expect(slothiveKeyOf('slothive-ai'), SlothiveService.otherAi.key);
    });

    test('is made from the user for a lane the desk adds later', () {
      expect(slothiveKeyOf('slothive-claude'), '@SLOTHIVE claude');
      expect(slothiveMatcherOf('@SLOTHIVE claude'), 'IN-USER,slothive-claude');
    });

    test('leads back to what the Core matches', () {
      expect(
        slothiveMatcherOf(SlothiveService.entrance.key),
        'PROCESS-NAME,cloudflared',
      );
      expect(
        slothiveMatcherOf(SlothiveService.chatGpt.key),
        'IN-USER,slothive-chatgpt',
      );
      expect(slothiveMatcherOf('@SLOTHIVE Bad Name'), isNull);
      expect(slothiveMatcherOf('@Other site'), isNull);
    });

    test('a route on a later lane reaches the Core as its user', () {
      const config = PatchClashConfig(
        slothAppRoutes: {'@SLOTHIVE claude': 'DIRECT', '@Site': 'DIRECT'},
        slothSites: {
          '@Site': ['DOMAIN-SUFFIX,site.example'],
        },
      );

      expect(config.siteRequest, {
        '@Site': ['DOMAIN-SUFFIX,site.example'],
        '@SLOTHIVE claude': ['IN-USER,slothive-claude'],
      });
    });
  });

  group('the desk\'s answer', () {
    test('gives its lanes and its switch', () {
      final reply = parseSlothiveReply({
        'kind': 'slothive-lanes',
        'version': 1,
        'on': false,
        'lanes': [
          {'user': 'slothive-chatgpt', 'name': 'ChatGPT'},
          {'user': 'slothive-claude', 'name': ' Claude '},
        ],
      });

      expect(reply?.on, isFalse);
      expect(reply?.lanes, {
        'slothive-chatgpt': 'ChatGPT',
        'slothive-claude': 'Claude',
      });
    });

    test('drops what is no lane and names a lane left unnamed', () {
      final reply = parseSlothiveReply({
        'kind': 'slothive-lanes',
        'lanes': [
          {'user': 'other-chatgpt', 'name': 'x'},
          {'user': 'slothive-Upper', 'name': 'x'},
          {'user': 'slothive-a,DIRECT', 'name': 'x'},
          {'user': 'slothive-plain'},
          {'user': 'slothive-long', 'name': 'n' * 41},
          'text',
        ],
      });

      expect(reply?.on, isTrue);
      expect(reply?.lanes, {
        'slothive-plain': 'plain',
        'slothive-long': 'long',
      });
    });

    test('is refused when it is some other page', () {
      expect(parseSlothiveReply({'kind': 'other', 'lanes': []}), isNull);
      expect(parseSlothiveReply({'kind': 'slothive-lanes'}), isNull);
      expect(parseSlothiveReply('<html>'), isNull);
    });
  });

  group('the lanes listed', () {
    List<String> shown(
      Map<String, String> known,
      List<String>? listed, [
      Set<String> seen = const {},
    ]) => [
      for (final lane in mergeSlothiveLanes(
        known: known,
        listed: listed,
        seen: seen,
        builtIn: builtIn,
      ))
        '${lane.name}:${lane.state.name}',
    ];

    test('are the build\'s own until the desk has answered', () {
      expect(shown(const {}, null), ['ChatGPT:listed', 'AI:listed']);
    });

    test('follow the desk, by the names it gives', () {
      expect(
        shown(
          const {'slothive-chatgpt': 'GPT', 'slothive-claude': 'Claude'},
          const ['slothive-claude', 'slothive-chatgpt'],
        ),
        ['Claude:listed', 'GPT:listed'],
      );
    });

    test('keep a lane the desk dropped, last, and drop one never met', () {
      expect(
        shown(
          const {'slothive-chatgpt': 'ChatGPT', 'slothive-old': 'Old'},
          const ['slothive-chatgpt'],
        ),
        ['ChatGPT:listed', 'Old:gone'],
      );
    });

    test('take in a lane seen at work that the desk has not named', () {
      expect(
        shown(
          const {'slothive-chatgpt': 'ChatGPT', 'slothive-old': 'Old'},
          const ['slothive-chatgpt'],
          const {'slothive-new', 'slothive-old', 'slothive-chatgpt'},
        ),
        ['ChatGPT:listed', 'new:found', 'Old:found'],
      );
    });
  });
}
