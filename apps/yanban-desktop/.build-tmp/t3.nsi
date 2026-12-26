Name "t"
OutFile "t2.exe"
SetCompressor /SOLID zlib
Section
SetOutPath "$PLUGINSDIR"
File /oname=x.exe "/home/hatch/workspace/yanban-go/release-1.3.21/build/yanban-desktop.exe"
SectionEnd
