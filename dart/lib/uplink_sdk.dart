/// # uplink_sdk
///
/// The Uplink protocol in Dart, for Flutter and for servers, held byte for byte to the app and to the Rust core by the
/// same test vectors: an install's keys and name, signing in to a relay's hub, rooms, a space's room, token and key
/// made from its seed, and the space's chat with its roles, all sealed end to end. The relay carries bytes it cannot
/// read.
///
/// ```dart
/// final keys = Keys.generate();
/// final space = Space.create('Lobby', keys);
/// final hub = await Hub.connect('wss://satellite.im/hub', keys, 'bot');
/// final chat = await SpaceChat.open(hub, space, 'Lobby bot');
/// chat.events.listen((e) {
///   if (e is MessageEvent) print('${e.message.name}: ${e.message.text}');
/// });
/// await chat.send('Hello from Dart');
/// ```
library;

export 'src/automod.dart';
export 'src/automod_signed.dart';
export 'src/chat.dart';
export 'src/crypto.dart';
export 'src/embed.dart';
export 'src/hub.dart';
export 'src/roster.dart';
export 'src/space.dart';
