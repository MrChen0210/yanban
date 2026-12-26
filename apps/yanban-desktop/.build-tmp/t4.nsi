Name "t"
OutFile "t4.exe"
SetCompressor lzma
Section
SetOutPath "$PLUGINSDIR"
File /oname=x.exe "/home/hatch/workspace/yanban-go/release-1.3.21/build/yanban-desktop.exe"
File /oname=y.exe "/home/hatch/workspace/yanban-go/release-1.3.21/build/yanban-installer.exe"
SectionEnd
