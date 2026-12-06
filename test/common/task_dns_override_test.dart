import 'package:fl_clash/common/common.dart';
import 'package:fl_clash/enum/enum.dart';
import 'package:fl_clash/models/models.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:yaml/yaml.dart';

const _profileDns = <String, dynamic>{
  'enable': true,
  'listen': '0.0.0.0:53',
  'nameserver': ['9.9.9.9'],
  'fallback-filter': {
    'geoip': false,
    'domain': ['keep.me'],
  },
};

const _dns = Dns(
  listen: ':1053',
  ipv6: true,
  nameserver: ['1.1.1.1'],
  fallbackFilter: FallbackFilter(geoip: true),
);

const _keys = {
  DnsOverrideKey.nameserver,
  DnsOverrideKey.fallbackFilterGeoip,
  DnsOverrideKey.ipv6,
};

Future<YamlMap> _dnsOf({
  required Map<String, dynamic> rawConfig,
  Dns dns = _dns,
  Set<DnsOverrideKey> keys = _keys,
  bool keepEmpty = false,
}) async {
  final result = await makeRealProfileTask(
    MakeRealProfileState(
      profilesPath: '/profiles',
      profileId: 1,
      rawConfig: rawConfig,
      realPatchConfig: const PatchClashConfig(),
      overrides: ProfileOverrides(dns: dns, dnsOverrideKeys: keys),
      keepEmptyDnsOverrides: keepEmpty,
      appendSystemDns: false,
      proxyGroups: const [],
      rules: const [],
      addedRules: const [],
      defaultUA: 'FlClash-Test',
    ),
  );
  final config = loadYaml(result.yaml) as YamlMap;
  return config['dns'] as YamlMap;
}

void main() {
  test('overrides only the selected DNS keys of an enabled profile', () async {
    final dns = await _dnsOf(rawConfig: {'dns': _profileDns});

    expect(dns['nameserver'], ['1.1.1.1']);
    expect(dns['ipv6'], true);
    expect(dns['listen'], '0.0.0.0:53');
    expect(dns['fallback-filter'], {
      'geoip': true,
      'domain': ['keep.me'],
    });
  });

  test('leaves an enabled profile alone without picked keys', () async {
    final dns = await _dnsOf(rawConfig: {'dns': _profileDns}, keys: {});

    expect(dns['nameserver'], privateDns);
    expect(dns['listen'], '0.0.0.0:53');
    expect(dns.containsKey('ipv6'), isFalse);
    expect(dns['fallback-filter'], {
      'geoip': false,
      'domain': ['keep.me'],
    });
  });

  test(
    'fills the minimal defaults plus overrides for a profile without DNS',
    () async {
      final dns = await _dnsOf(rawConfig: {});

      expect(dns, {
        'enable': true,
        'enhanced-mode': 'fake-ip',
        'nameserver': ['1.1.1.1'],
        'respect-rules': true,
        'fallback': [],
        'direct-nameserver': domesticDns,
        'proxy-server-nameserver': domesticDns,
        'ipv6': true,
        'fallback-filter': {'geoip': true},
      });
    },
  );

  test('a key picked without a value writes nothing', () async {
    final dns = await _dnsOf(
      rawConfig: {'dns': _profileDns},
      dns: const Dns(nameserver: [], listen: ''),
      keys: {DnsOverrideKey.nameserver, DnsOverrideKey.listen},
    );

    expect(dns['nameserver'], privateDns);
    expect(dns['listen'], '0.0.0.0:53');
  });

  test('an app entry emptied over a subscription replaces its value, save '
      'nameserver', () async {
    final dns = await _dnsOf(
      rawConfig: {'dns': _profileDns},
      dns: const Dns(
        nameserver: [],
        listen: '',
        fallbackFilter: FallbackFilter(domain: []),
      ),
      keys: {
        DnsOverrideKey.nameserver,
        DnsOverrideKey.listen,
        DnsOverrideKey.fallbackFilterDomain,
      },
      keepEmpty: true,
    );

    expect(dns['nameserver'], privateDns);
    expect(dns['listen'], '');
    expect(dns['fallback-filter'], {'geoip': false, 'domain': []});
  });

  group('private lookups', () {
    Future<YamlMap> plain(
      Map<String, dynamic> rawConfig, {
      Dns dns = const Dns(),
      Set<DnsOverrideKey> keys = const {},
      bool system = false,
      bool keepEmpty = false,
    }) async {
      final result = await makeRealProfileTask(
        MakeRealProfileState(
          profilesPath: '/profiles',
          profileId: 1,
          rawConfig: rawConfig,
          realPatchConfig: const PatchClashConfig(),
          overrides: ProfileOverrides(dns: dns, dnsOverrideKeys: keys),
          keepEmptyDnsOverrides: keepEmpty,
          appendSystemDns: system,
          proxyGroups: const [],
          rules: const [],
          addedRules: const [],
          defaultUA: 'FlClash-Test',
        ),
      );
      return (loadYaml(result.yaml) as YamlMap)['dns'] as YamlMap;
    }

    const domestic = <String, dynamic>{
      'enable': true,
      'enhanced-mode': 'redir-host',
      'nameserver': ['223.5.5.5', '119.29.29.29'],
      'fallback': ['114.114.114.114'],
      'nameserver-policy': {'geosite:cn': '223.5.5.5'},
    };

    test('a profile without DNS asks abroad through the proxy', () async {
      final dns = await plain({});

      expect(dns['respect-rules'], true);
      expect(dns['nameserver'], privateDns);
      expect(dns['direct-nameserver'], domesticDns);
      expect(dns['proxy-server-nameserver'], domesticDns);
      expect(dns['enhanced-mode'], 'fake-ip');
    });

    test('a subscription naming domestic servers is covered too', () async {
      final dns = await plain({'dns': domestic});

      expect(dns['respect-rules'], true);
      expect(dns['nameserver'], privateDns);
      expect(dns['fallback'], isEmpty);
      expect(dns['direct-nameserver'], domesticDns);
      expect(dns['proxy-server-nameserver'], domesticDns);
      expect(dns['enhanced-mode'], 'redir-host');
      expect(dns['nameserver-policy'], {'geosite:cn': '223.5.5.5'});
    });

    test('a subscription keeps its own direct and node servers', () async {
      final dns = await plain({
        'dns': {
          ...domestic,
          'direct-nameserver': ['223.6.6.6'],
          'proxy-server-nameserver': ['119.28.28.28'],
        },
      });

      expect(dns['direct-nameserver'], ['223.6.6.6']);
      expect(dns['proxy-server-nameserver'], ['119.28.28.28']);
    });

    test('servers the user picks win', () async {
      final dns = await plain(
        {'dns': domestic},
        dns: const Dns(nameserver: ['9.9.9.9'], fallback: ['149.112.112.112']),
        keys: {DnsOverrideKey.nameserver, DnsOverrideKey.fallback},
      );

      expect(dns['nameserver'], ['9.9.9.9']);
      expect(dns['fallback'], ['149.112.112.112']);
      expect(dns['respect-rules'], true);
    });

    test('emptied node servers are refilled, or the core refuses the '
        'config', () async {
      final dns = await plain(
        {'dns': domestic},
        dns: const Dns(proxyServerNameserver: []),
        keys: {DnsOverrideKey.proxyServerNameserver},
        keepEmpty: true,
      );

      expect(dns['proxy-server-nameserver'], domesticDns);
    });

    test('the system resolver only joins the direct servers', () async {
      for (final rawConfig in [
        <String, dynamic>{},
        <String, dynamic>{'dns': domestic},
      ]) {
        final dns = await plain(rawConfig, system: true);

        expect(dns['direct-nameserver'], [...domesticDns, 'system://']);
        expect(dns['nameserver'], privateDns);
        expect(dns['proxy-server-nameserver'], domesticDns);
        expect(dns['fallback'], isEmpty);
      }
    });
  });
}
