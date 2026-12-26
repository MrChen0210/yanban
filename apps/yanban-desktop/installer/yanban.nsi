; 研伴图形安装向导（NSIS）
; 选型：NSIS 为当前最流行 Windows 安装器（WinGet 目录统计 25.3% 第一，
; electron-builder/Tauri/cc-haha 均用 NSIS 多用户选择页）。
; 向导只负责界面，安装逻辑复用已验收的 Go 安装核心（覆盖升级判定、
; 陌生目录拦截、卸载保数据、受限更新服务），不重复实现。
; 构建：makensis /DVERSION=1.3.16 /DPAYLOAD=<主程序exe> /DCORE=<Go安装核心exe> yanban.nsi

Unicode True
!ifndef VERSION
  !define VERSION "1.3.16"
!endif
!ifndef PAYLOAD
  !define PAYLOAD "yanban-desktop.exe"
!endif
!ifndef CORE
  !define CORE "yanban-installer.exe"
!endif
!ifndef OUTFILE
  !define OUTFILE "yanban-${VERSION}-setup.exe"
!endif

Name "研伴 ${VERSION}"
OutFile "${OUTFILE}"
BrandingText "研伴"
SetCompressor /SOLID lzma
SetCompressorDictSize 64

; 多用户：所有用户默认在上（cc-haha 同款选择页），仅为我不弹管理员确认
!define MULTIUSER_EXECUTIONLEVEL Highest
!define MULTIUSER_MUI
!define MULTIUSER_INSTALLMODE_COMMANDLINE
!define MULTIUSER_INSTALLMODE_INSTDIR "Yanban"
!include "MultiUser.nsh"
!include "MUI2.nsh"
!include "LogicLib.nsh"

; 取消确认弹窗
!define MUI_ABORTWARNING
!define MUI_ABORTWARNING_TEXT "确定要取消安装研伴吗？"
!define MUI_ICON "${NSISDIR}\Contrib\Graphics\Icons\modern-install.ico"
!define MUI_UNICON "${NSISDIR}\Contrib\Graphics\Icons\modern-uninstall.ico"

Var ScopeArg
Var ExitCode

!insertmacro MUI_PAGE_WELCOME
!insertmacro MULTIUSER_PAGE_INSTALLMODE
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!define MUI_FINISHPAGE_RUN "$INSTDIR\yanban-desktop.exe"
!define MUI_FINISHPAGE_RUN_TEXT "立即运行研伴"
!insertmacro MUI_PAGE_FINISH

!insertmacro MUI_LANGUAGE "SimpChinese"

Function .onInit
  !insertmacro MULTIUSER_INIT
FunctionEnd

Section "研伴" SecMain
  SetOutPath "$PLUGINSDIR"
  File /oname=yanban-desktop.exe "${PAYLOAD}"
  File /oname=yanban-installer.exe "${CORE}"

  ${If} $MultiUser.InstallMode == "AllUsers"
    StrCpy $ScopeArg "all-users"
  ${Else}
    StrCpy $ScopeArg "current-user"
  ${EndIf}

  DetailPrint "正在安装研伴 ${VERSION} 到 $INSTDIR ..."
  DetailPrint "已有研伴目录将自动覆盖升级，项目和设置保留。"
  ; Go 核心：覆盖升级判定/陌生目录拦截(2)/需管理员(3)/快捷方式/注册表/更新任务
  ${If} $ScopeArg == "all-users"
    ExecWait '"$PLUGINSDIR\yanban-installer.exe" install --payload "$PLUGINSDIR\yanban-desktop.exe" --version ${VERSION} --scope $ScopeArg --target "$INSTDIR" --register-update-task' $ExitCode
  ${Else}
    ExecWait '"$PLUGINSDIR\yanban-installer.exe" install --payload "$PLUGINSDIR\yanban-desktop.exe" --version ${VERSION} --scope $ScopeArg --target "$INSTDIR"' $ExitCode
  ${EndIf}

  ${If} $ExitCode == 0
    DetailPrint "安装完成。"
  ${ElseIf} $ExitCode == 2
    MessageBox MB_ICONSTOP|MB_OK "目标目录不是研伴的安装目录，里面有其他文件。为避免误删，安装已取消，什么都没有写入。$\n$\n请选择空目录，或已有研伴的目录（将覆盖升级）。"
    Abort
  ${ElseIf} $ExitCode == 3
    MessageBox MB_ICONEXCLAMATION|MB_OK "为所有用户安装需要管理员确认。旧版本已原样保留。$\n$\n请以管理员身份重新运行，或返回选择「仅为我安装」。"
    Abort
  ${Else}
    MessageBox MB_ICONSTOP|MB_OK "安装未完成（代码 $ExitCode），旧版本已保留。请重试。"
    Abort
  ${EndIf}
SectionEnd
