import 'dart:io';

export 'dart:io' show FileSystemException;

Map<String, String> get environment => Platform.environment;

String get pathSeparator => Platform.pathSeparator;

bool get isWindows => Platform.isWindows;

bool get isMacOS => Platform.isMacOS;

String resolveDirectorySymbolicLinksSync(String path) =>
    Directory(path).resolveSymbolicLinksSync();

String resolveFileSymbolicLinksSync(String path) =>
    File(path).resolveSymbolicLinksSync();

String fileParentPath(String path) => File(path).parent.path;

String readFileAsStringSync(String path) => File(path).readAsStringSync();

bool fileExistsSync(String path) => File(path).existsSync();

void deleteFileSync(String path) => File(path).deleteSync();

bool directoryExistsSync(String path) => Directory(path).existsSync();

Iterable<List<int>> readKimiDesktopBlobs(String path) => Directory(path)
    .listSync()
    .whereType<File>()
    .where((f) => f.path.endsWith('.log') || f.path.endsWith('.ldb'))
    .map((f) => f.readAsBytesSync());
